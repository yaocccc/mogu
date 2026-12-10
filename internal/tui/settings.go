package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/tui/render/frame"
)

// ---- settings (/setting) ----

// openSettings is the entry point for client preferences. Theme previews
// live inside this popup; leaving the Dashboard editor also returns here.
func (m *Model) openSettings(selected string) tea.Cmd {
	p := m.findPopup("setting")
	if p == nil {
		p = newPopup(kindList, "")
		p.tag = "setting"
		p.choose = func(m *Model, o option) tea.Cmd { return m.chooseSetting(p, o.value) }
		m.push(p)
	}
	m.refreshSettings(p, selected)
	return nil
}

func (m *Model) refreshSettings(p *popup, selected string) {
	if selected == "" {
		if o, ok := p.chosen(); ok {
			selected = o.value
		}
	}
	side := m.tr("Left", "左侧")
	if m.opts.SidebarRight {
		side = m.tr("Right", "右侧")
	}
	layout := m.opts.Dashboard.Normalized()
	shown := 0
	for _, w := range layout {
		if !w.Hidden {
			shown++
		}
	}
	p.title = m.tr("Settings", "设置")
	p.options = []option{
		{value: "theme", label: m.tr("Theme", "主题"), detail: m.opts.ThemeName, hint: m.tr("Browse color palettes", "浏览配色方案")},
		{value: "sidebar", label: m.tr("Sidebar position", "侧栏位置"), detail: side, hint: m.tr("Dock the sidebar on either edge", "切换侧栏停靠方向")},
		{value: "dashboard", label: "Dashboard", detail: fmt.Sprintf(m.tr("%d/%d widgets shown", "显示 %d/%d 个组件"), shown, len(layout)), hint: m.tr("Show, hide or reorder widgets", "选择要显示的组件并调整顺序")},
		{value: "language", label: m.tr("Language", "语言"), detail: languageName(m.language), hint: m.tr("Switch the interface language", "切换界面显示语言")},
		{value: "messages", label: m.tr("Message style", "消息列表样式"), detail: m.messageStyleName(), hint: m.tr("Cycle conversation layouts", "切换对话消息的排版")},
		{value: "links", label: m.tr("Clicking files and links", "点击文件和链接"), detail: m.linkClickName(), hint: m.tr("Choose what a click does", "选择单击时打开还是复制")},
	}
	p.selected = 0
	p.selectValue(selected)
	p.help = m.keyLabel("tui.select.confirm") + m.tr(" open/switch · ", " 打开/切换 · ") + m.keyLabel("tui.select.cancel") + m.tr(" close", " 关闭")
}

// Wide terminals get a detail pane. On shorter or narrower terminals, keep
// the values inline so inspecting a preference never requires another screen.
func (m *Model) renderSettings(p *popup, w, avail int) ([]string, popupGeom) {
	boxW := min(100, w-2)
	inner := boxW - 6 // rounded frame and two cells of padding on either side
	t := m.opts.Theme
	body := func(s string) string { return "│  " + fit(s, inner) + "  │" }
	right := func(s string, width int) string {
		s = ansi.Truncate(s, width, "…")
		return strings.Repeat(" ", max(0, width-ansi.StringWidth(s))) + s
	}
	labelW := (inner - 4) / 2
	valueW := inner - 4 - labelW
	columns := func(marker, label, value string) string {
		return body(marker + clip(label, labelW) + "  " + right(value, valueW))
	}
	rule := body(paint(strings.Repeat("─", inner), t.Border))
	selected := p.options[p.selected]
	wide := boxW >= 84 && avail >= 20
	leftW := inner * 11 / 20
	rightW := inner - leftW - 3
	split := func(left, right string) string {
		return body(fit(left, leftW) + paint(" │ ", t.Border) + fit(right, rightW))
	}
	position := fmt.Sprintf("%d / %d", p.selected+1, len(p.options))
	header := body(fit(bold(p.title, t.Accent), inner-ansi.StringWidth(position)) + paint(position, t.Muted))
	columnHeader := columns("  ", paint(m.tr("Preference", "设置项"), t.Muted), paint(m.tr("Current value", "当前值"), t.Muted))
	if wide {
		columnHeader = split(paint(m.tr("Preferences", "设置项"), t.Muted), paint(m.tr("Selected preference", "所选设置"), t.Muted))
	}
	rows := []string{
		"╭" + strings.Repeat("─", boxW-2) + "╮", header,
		body(paint(m.tr("Appearance & interaction", "外观与交互"), t.Muted)),
		columnHeader, rule,
	}
	const footerRows = 3
	room := avail - len(rows) - footerRows
	stride := 1
	if room >= 2*len(p.options) {
		stride = 2
	}
	n := min(len(p.options), room/stride)
	p.top = max(0, min(p.top, len(p.options)-n))
	p.top = max(p.selected-n+1, min(p.top, p.selected))
	g := popupGeom{active: true, w: boxW, optionY: len(rows), optionStride: stride, rows: n, first: p.top}
	var detail []string
	if wide {
		g.optionRight = 3 + leftW
		detail = append(detail, bold(line(selected.label), t.Text), "", paint(m.tr("Current value", "当前值"), t.Muted))
		for _, s := range wrapText(selected.detail, rightW) {
			detail = append(detail, bold(s, t.Accent))
		}
		detail = append(detail, "")
		for _, s := range wrapText(selected.hint, rightW) {
			detail = append(detail, paint(s, t.Muted))
		}
	}
	detailLine := func(i int) string {
		if i < len(detail) {
			return detail[i]
		}
		return ""
	}
	selectedStyle := lipgloss.NewStyle().Bold(true)
	if t.Accent != "" {
		selectedStyle = selectedStyle.Foreground(lipgloss.Color(t.Accent))
	}
	if t.UserBackground != "" {
		selectedStyle = selectedStyle.Background(lipgloss.Color(t.UserBackground))
	}
	for i := p.top; i < p.top+n; i++ {
		o := p.options[i]
		marker, label, value := "  ", line(o.label), line(o.detail)
		if wide {
			content := "  " + label
			if i == p.selected {
				content = selectedStyle.Render(clip("▸ "+label, leftW))
			}
			k := (i - p.top) * stride
			rows = append(rows, split(content, detailLine(k)), split("  "+paint(value, t.Muted), detailLine(k+1)))
			continue
		}
		rail := "  "
		if i == p.selected {
			marker, rail = bold("▸ ", t.Accent), paint("│ ", t.Accent)
			label, value = bold(label, t.Accent), bold(value, t.Accent)
		}
		rows = append(rows, columns(marker, label, value))
		if stride == 2 {
			rows = append(rows, body(rail+paint(line(o.hint), t.Muted)))
		}
	}
	action := m.tr("switch", "切换")
	if selected.value == "theme" || selected.value == "dashboard" {
		action = m.tr("open", "打开")
	}
	help := m.keyLabel("tui.select.confirm") + " " + action + "  ·  " + m.keyLabel("tui.select.cancel") + m.tr(" close", " 关闭")
	if n < len(p.options) {
		help = fmt.Sprintf("%d–%d/%d  ·  %s", p.top+1, p.top+n, len(p.options), help)
	}
	rows = append(rows, rule, body(paint(help, t.Muted)), "╰"+strings.Repeat("─", boxW-2)+"╯")
	g.h = len(rows)
	return frame.Gradient("popup", rows, boxW, t), g
}

// messageStyleName describes the message list style.
func (m *Model) messageStyleName() string {
	switch m.opts.Theme.MessageStyle {
	case config.MessageStyle2:
		return "style 2"
	case config.MessageStyle3:
		return "style 3"
	}
	return "style 1"
}

// linkClickName describes what clicking a file or link does.
func (m *Model) linkClickName() string {
	if m.opts.LinkClick == config.LinkClickCopy {
		return m.tr("Copy to the clipboard", "复制到剪贴板")
	}
	return m.tr("Open (browser / $EDITOR)", "打开（浏览器 / $EDITOR）")
}

func (m *Model) chooseSetting(p *popup, value string) tea.Cmd {
	switch value {
	case "theme":
		return m.settingsThemes(p)
	case "sidebar":
		next := "right"
		if m.opts.SidebarRight {
			next = "left"
		}
		cmd := m.sidebarCommand(next)
		m.push(p) // choosing popped the list; stay on the same row
		m.refreshSettings(p, value)
		return cmd
	case "language":
		next := i18n.Chinese
		if m.language == i18n.Chinese {
			next = i18n.English
		}
		m.setLanguage(next)
		if err := config.SaveLanguage(next); err != nil {
			m.fail(m.tr("Language switched, but saving failed: ", "语言已切换，但保存失败：") + err.Error())
		} else {
			m.notice(m.tr("Language saved: ", "语言已保存：") + languageName(next))
		}
		m.push(p) // choosing popped the list; stay on the same row
		m.refreshSettings(p, value)
		return nil
	case "links":
		next := config.LinkClickCopy
		if m.opts.LinkClick == config.LinkClickCopy {
			next = config.LinkClickOpen
		}
		m.opts.LinkClick = next
		if err := config.SaveLinkClick(next); err != nil {
			m.fail(m.tr("Switched, but saving failed: ", "已切换，但保存失败：") + err.Error())
		} else {
			m.notice(m.tr("Clicking files and links: ", "点击文件和链接：") + m.linkClickName())
		}
		m.push(p) // choosing popped the list; stay on the same row
		m.refreshSettings(p, value)
		return nil
	case "messages":
		styles := config.MessageStyles()
		next := styles[0]
		for i, s := range styles {
			if s == m.opts.Theme.MessageStyle {
				next = styles[(i+1)%len(styles)]
			}
		}
		m.setMessageStyle(next)
		if err := config.SaveMessageStyle(next); err != nil {
			m.fail(m.tr("Switched, but saving failed: ", "已切换，但保存失败：") + err.Error())
		} else {
			m.notice(m.tr("Message style: ", "消息列表样式：") + m.messageStyleName())
		}
		m.push(p) // choosing popped the list; stay on the same row
		m.refreshSettings(p, value)
		return nil
	case "dashboard":
		return m.settingsDashboard(p)
	}
	return nil
}
