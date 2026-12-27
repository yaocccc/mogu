package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
)

const dashboardApplyID = "apply-layout"

// Draft state is private to this visit. Normalized returns a new slice;
// editing the welcome replaces the pointer, never its target.
type dashboardPage struct {
	layout  config.DashboardLayout
	welcome *string
	titles  map[string]string // active registrations only, never persisted
}

func (d *dashboardPage) available(id string) bool {
	return config.DashboardWidgetName(id) != "" || d.titles[id] != ""
}

func (m *Model) populateDashboardWidgets(d *dashboardPage) {
	d.titles = make(map[string]string)
	counts := make(map[string]int)
	for _, widget := range config.DashboardLayout(nil).Normalized() {
		counts[m.dashboardWidgetName(widget.ID)]++
	}
	var ids []string
	for _, w := range m.pluginWidgets() {
		if w.Kind != "sidebar" {
			id := widgetKey(w)
			ids = append(ids, id)
			d.titles[id] = m.widgetTitle(w)
			counts[d.titles[id]]++
		}
	}
	for key, title := range d.titles {
		if counts[title] > 1 {
			_, id, _ := strings.Cut(key, ":")
			d.titles[key] = id + " · " + title
		}
	}
	d.layout = d.layout.WithPlugins(ids)
}

// Keep draft positions and visibility while registrations come and go.
func (m *Model) syncDashboardWidgets() {
	p := m.findPopup("setting")
	if p == nil || p.settings.dashboard == nil {
		return
	}
	d := p.settings.dashboard
	m.populateDashboardWidgets(d)
	if p.stash == d {
		o, _ := p.chosen()
		m.refreshDashboardSettings(p, o.value)
	}
}

func (m *Model) settingsDashboard(p *popup) tea.Cmd {
	if p.settings.dashboard == nil {
		p.settings.dashboard = &dashboardPage{layout: m.opts.Dashboard.Normalized(), welcome: m.opts.DashboardWelcome}
	}
	d := p.settings.dashboard
	m.populateDashboardWidgets(d)
	p.stash = d
	apply := func(m *Model) tea.Cmd {
		if err := config.SaveDashboardPrefs(d.layout, d.welcome); err != nil {
			return m.fail(m.tr("Could not save Dashboard: ", "保存 Dashboard 失败：") + err.Error())
		}
		m.opts.Dashboard, m.opts.DashboardWelcome = slices.Clone(d.layout), d.welcome
		m.notice(m.tr("Dashboard saved", "首页设置已保存"))
		return nil
	}
	activate := func(m *Model, id string, move int) tea.Cmd {
		switch id {
		case dashboardApplyID:
			if move == 0 {
				return apply(m)
			}
		case dashboardRestoreID:
			if move == 0 {
				d.layout = config.DashboardLayout(nil).WithPlugins(m.dashboardWidgetIDs())
			}
		case dashboardWelcomeID:
			if move == 0 {
				m.editDashboardWelcomeDraft(d)
			}
		default:
			i := slices.IndexFunc(d.layout, func(w config.DashboardWidget) bool { return w.ID == id })
			if i < 0 {
				return nil
			}
			if move == 0 {
				d.layout[i].Hidden = !d.layout[i].Hidden
			} else {
				for j := i + move; j >= 0 && j < len(d.layout); j += move {
					if d.available(d.layout[j].ID) {
						d.layout[i], d.layout[j] = d.layout[j], d.layout[i]
						break
					}
				}
			}
		}
		m.refreshDashboardSettings(p, id)
		return nil
	}
	p.choose = func(m *Model, o option) tea.Cmd { m.push(p); return activate(m, o.value, 0) }
	p.extra = func(m *Model, p *popup, ch string) (tea.Cmd, bool) {
		if ch == "ctrl+s" {
			return apply(m), true
		}
		o, ok := p.chosen()
		move, known := map[string]int{"space": 0, "[": -1, "]": 1}[ch]
		if !ok || !known {
			return nil, false
		}
		return activate(m, o.value, move), true
	}
	m.refreshDashboardSettings(p, "")
	m.push(p)
	return nil
}

func (m *Model) refreshDashboardSettings(p *popup, selected string) {
	d := p.stash.(*dashboardPage)
	p.title = m.tr("Settings / Dashboard", "设置 / 首页")
	p.help = m.tr("space toggle · [ ] move · ^S save · ", "space 切换 · [ ] 移动 · ^S 保存 · ") + m.keyLabel("tui.select.cancel") + m.tr(" close", " 关闭")
	p.options = nil
	for _, w := range d.layout {
		if !d.available(w.ID) {
			continue
		}
		mark := render.Variant(w.Hidden, "[ ] ", "[✓] ")
		p.options = append(p.options, option{value: w.ID, label: mark + cmp.Or(d.titles[w.ID], m.dashboardWidgetName(w.ID))})
	}
	p.options = append(p.options, option{value: dashboardWelcomeID, label: m.tr("Welcome message…", "欢迎语…")}, option{value: dashboardRestoreID, label: m.tr("Restore default layout", "恢复默认布局")}, option{value: dashboardApplyID, label: m.tr("Apply and save", "应用并保存")})
	p.selected = 0
	p.selectValue(selected)
}

func (m *Model) editDashboardWelcomeDraft(d *dashboardPage) {
	p := newPopup(kindEditor, m.tr("Dashboard welcome message", "Dashboard 欢迎语"))
	p.hasEdit = true
	p.message = m.tr("One line per row. Leave blank to hide the heading.", "每行一段。留空可隐藏标题。")
	p.help = m.tr("^S keep in draft · ", "^S 更新草稿 · ") + m.keyLabel("tui.select.cancel") + m.tr(" cancel", " 取消")
	initial := render.DashboardWelcomeText(d.welcome, m.opts.Theme.Language)
	p.edit.SetValue(initial)
	p.submit = func(_ *Model, value string) tea.Cmd {
		if strings.TrimSpace(value) == "" {
			value = ""
		}
		if value != initial {
			d.welcome = &value
		}
		return nil
	}
	m.push(p)
}

func (m *Model) dashboardSample(d *dashboardPage, w, rw, height int) []string {
	t := m.opts.Theme
	var names []string
	overview := -1
	count := 0
	for _, widget := range d.layout {
		if !d.available(widget.ID) {
			continue
		}
		count++
		if !widget.Hidden {
			if widget.ID == "overview" {
				overview = len(names)
			}
			names = append(names, cmp.Or(d.titles[widget.ID], m.dashboardWidgetName(widget.ID)))
		}
	}
	heading := m.tr("Layout preview", "布局预览")
	if rw < 20 {
		heading = m.tr("Preview", "布局预览")
	}
	sample := []string{paint(fmt.Sprintf("%s %d/%d", heading, len(names), count), t.Muted)}
	if s := line(render.DashboardWelcomeText(d.welcome, m.opts.Theme.Language)); s != "" {
		sample = append(sample, bold(clip(s, rw), t.Accent))
	}
	// Mirror the Dashboard grid when there is room for readable names.
	cols := render.Variant(rw >= 24 && w-2*max(min(4, w/20), (w-98)/2) >= 62, 2, 1)
	for i := 0; i < len(names); {
		n := min(cols, len(names)-i)
		if i == overview || i+1 == overview {
			n = 1
		}
		if len(sample) == height-1 && i+n < len(names) {
			sample = append(sample, paint(fmt.Sprintf(m.tr("+%d more", "另有 %d 项"), len(names)-i), t.Muted))
			break
		}
		s := "· " + names[i]
		if n == 2 {
			s = clip(s, (rw-1)/2) + " · " + names[i+1]
		}
		i += n
		sample = append(sample, paint(clip(s, rw), t.Text))
	}
	if len(names) == 0 {
		sample = append(sample, paint(m.tr("No widgets shown", "未显示组件"), t.Muted))
	}
	return sample
}
