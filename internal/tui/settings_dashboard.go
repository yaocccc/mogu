package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/render/frame"
)

const dashboardApplyID = "apply-layout"

// Draft state is private to this visit. Normalized returns a new slice;
// editing the welcome replaces the pointer, never its target.
type dashboardPage struct {
	layout  config.DashboardLayout
	welcome *string
}

func (m *Model) settingsDashboard(p *popup) tea.Cmd {
	d := &dashboardPage{layout: m.opts.Dashboard.Normalized(), welcome: m.opts.DashboardWelcome}
	oldChoose := p.choose
	p.stash = d
	back := func(m *Model) tea.Cmd {
		p.stash, p.cancel, p.extra, p.choose = nil, nil, nil, oldChoose
		p.top = 0
		m.refreshSettings(p, "dashboard")
		m.push(p)
		return nil
	}
	apply := func(m *Model) tea.Cmd {
		if err := config.SaveDashboardPrefs(d.layout, d.welcome); err != nil {
			m.fail(m.tr("Could not save Dashboard: ", "保存 Dashboard 失败：") + err.Error())
			return nil
		}
		m.opts.Dashboard, m.opts.DashboardWelcome = d.layout, d.welcome
		m.pop(p)
		return back(m)
	}
	activate := func(m *Model, id string, move int) tea.Cmd {
		switch id {
		case dashboardApplyID:
			if move == 0 {
				return apply(m)
			}
		case dashboardRestoreID:
			if move == 0 {
				d.layout = config.DashboardLayout(nil).Normalized()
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
			} else if j := i + move; j >= 0 && j < len(d.layout) {
				d.layout[i], d.layout[j] = d.layout[j], d.layout[i]
			}
		}
		m.refreshDashboardSettings(p, id)
		return nil
	}
	p.cancel = back
	p.choose = func(m *Model, o option) tea.Cmd { m.push(p); return activate(m, o.value, 0) }
	p.extra = func(m *Model, p *popup, ch string) (tea.Cmd, bool) {
		if ch == "ctrl+s" {
			return apply(m), true
		}
		o, ok := p.chosen()
		if !ok {
			return nil, false
		}
		switch ch {
		case "space":
			return activate(m, o.value, 0), true
		case "[":
			return activate(m, o.value, -1), true
		case "]":
			return activate(m, o.value, 1), true
		}
		return nil, false
	}
	p.selected, p.top = 0, 0
	m.refreshDashboardSettings(p, "")
	m.push(p)
	return nil
}

func (m *Model) refreshDashboardSettings(p *popup, selected string) {
	d := p.stash.(*dashboardPage)
	p.title = m.tr("Settings / Dashboard", "设置 / Dashboard")
	p.help = m.tr("Space toggle · [ ] move · Ctrl+S save · ", "Space 切换 · [ ] 移动 · Ctrl+S 保存 · ") + m.keyLabel("tui.select.cancel") + m.tr(" back", " 返回")
	p.options = p.options[:0]
	for _, w := range d.layout {
		state := m.tr("[on]  ", "[显示] ")
		if w.Hidden {
			state = m.tr("[off] ", "[隐藏] ")
		}
		p.options = append(p.options, option{value: w.ID, label: state + m.dashboardWidgetName(w.ID)})
	}
	p.options = append(p.options, option{value: dashboardWelcomeID, label: m.tr("Welcome message…", "欢迎语…")}, option{value: dashboardRestoreID, label: m.tr("Restore default layout", "恢复默认布局")}, option{value: dashboardApplyID, label: m.tr("Apply and save", "应用并保存")})
	p.selectValue(selected)
}

func (m *Model) editDashboardWelcomeDraft(d *dashboardPage) {
	p := newPopup(kindEditor, m.tr("Dashboard welcome message", "Dashboard 欢迎语"))
	p.message = m.tr("One line per row. Leave blank to hide the heading.", "每行一段。留空可隐藏标题。")
	p.help = m.tr("Ctrl+S keep in draft · ", "Ctrl+S 更新草稿 · ") + m.keyLabel("tui.select.cancel") + m.tr(" cancel", " 取消")
	initial := render.DashboardWelcomeText(d.welcome, m.language)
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

func (m *Model) renderDashboardPage(p *popup, d *dashboardPage, w, h int) ([]string, popupGeom) {
	if w < 26 || h < 7 {
		return m.compactPopup(p, w, h, p.visible())
	}
	bw := min(100, w-2)
	inner := bw - 4
	t := m.opts.Theme
	row := func(s string) string { return "│ " + fit(s, inner) + " │" }
	wide := bw >= 66 && h >= 11
	listW := inner
	if wide {
		listW = inner / 2
	}
	var names []string
	for _, widget := range d.layout {
		if !widget.Hidden {
			names = append(names, m.dashboardWidgetName(widget.ID))
		}
	}
	summary := fmt.Sprintf(m.tr("%d/%d shown", "显示 %d/%d 项"), len(names), len(d.layout))
	colsTitle := summary
	var sample []string
	if wide {
		colsTitle = fit(summary, listW) + " │ " + m.tr("Layout preview", "布局预览")
		rw := inner - listW - 3
		if s := line(render.DashboardWelcomeText(d.welcome, m.language)); s != "" {
			sample = append(sample, bold(clip(s, rw), t.Accent))
		}
		// The full-sized dashboard uses two columns with >=62 content cells
		// after edge insets. Represent those columns at preview scale.
		cols := 1
		if w-2*max(min(4, w/20), (w-98)/2) >= 62 {
			cols = 2
		}
		for i := 0; i < len(names); i += cols {
			s := "· " + names[i]
			if cols == 2 {
				half := (rw - 1) / 2
				s = clip(s, half)
				if i+1 < len(names) {
					s += " · " + names[i+1]
				}
			}
			sample = append(sample, paint(clip(s, rw), t.Text))
		}
		if len(names) == 0 {
			sample = append(sample, paint(m.tr("No widgets shown", "未显示组件"), t.Muted))
		}
	}
	rows := []string{"╭" + strings.Repeat("─", bw-2) + "╮", row(bold(p.title, t.Accent)), row(paint(colsTitle, t.Muted))}
	n := min(len(p.options), h-len(rows)-2)
	p.top = max(0, min(p.top, len(p.options)-n))
	p.top = max(p.selected-n+1, min(p.top, p.selected))
	g := popupGeom{active: true, w: bw, optionY: len(rows), first: p.top, rows: n}
	if wide {
		g.optionRight = 2 + listW
	}
	for i := 0; i < n; i++ {
		idx := p.top + i
		label := "  " + p.options[idx].label
		if idx == p.selected {
			label = bold("▸ "+p.options[idx].label, t.Accent)
		}
		s := clip(label, listW)
		if wide {
			s += " │ "
			if i < len(sample) {
				s += sample[i]
			}
		}
		rows = append(rows, row(s))
	}
	rows = append(rows, row(paint(p.help, t.Muted)), "╰"+strings.Repeat("─", bw-2)+"╯")
	g.h = len(rows)
	return frame.Gradient("popup", rows, bw, t), g
}
