package tui

import (
	"cmp"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/render/frame"
)

type settingGroupHit struct {
	id          string
	x, y, width int
}

// Group tabs sit on top like the model picker's backend tabs, so the
// content keeps the full width and the frame stays put between groups.
func (m *Model) renderSettings(p *popup, w, avail int) ([]string, popupGeom) {
	var groups []pickerFilter
	for _, o := range m.settingGroups() {
		groups = append(groups, pickerFilter{o.value, o.label})
	}
	bw := min(100, w-2)
	usage, _ := p.stash.(*usagePage)
	var title string
	if usage != nil {
		// Keep the target visible even when a click acts on an unselected row.
		title = m.settingsHost()
		need := ansi.StringWidth(title) + 5 // frame.Outline adds "╭─ " and " ╮"
		usage.target = ""
		switch {
		case title == "":
			title = m.tr("Unknown daemon", "未知 daemon")
		case need > w-2:
			title = m.tr("Enlarge for daemon name", "放大窗口以显示主机名")
		default:
			bw = max(bw, need)
			usage.target = title
		}
	}
	inner := bw - 6 // frame and two cells of padding on either side
	height := min(settingDetailRows, avail-6)
	wide := w >= 60 && avail >= 12
	plugins, _ := p.stash.(*pluginsPage)
	var catalog *popup
	if wide && plugins != nil && p.options[0].value != "refresh" {
		catalog = cmp.Or(plugins.list, p)
	}
	t := m.opts.Theme
	body := func(s string) string { return "  " + fit(s, inner) + "  " }
	help := m.settingsHelp(p, inner)
	var g popupGeom
	var middle, right []string
	rule := body(paint(strings.Repeat("─", inner), t.Border))
	listW := max(15, (inner-3)*2/5) // at least 15 cells for IDs and 18 for controls
	tabs := filterTabs(groups, p.settings.group, inner)
	hits := make([]settingGroupHit, len(tabs))
	for i, tab := range tabs {
		hits[i] = settingGroupHit{tab.id, 3 + tab.x, 1, tab.width}
	}
	if catalog != nil {
		width := inner - listW - 3
		// Both columns share the catalog's viewport while focus moves between
		// them. Daemon switches also accept direct clicks from the catalog.
		g = catalog.settingsWindow(bw, 3, height)
		g.active = catalog == p
		g.optionLeft = 3
		g.optionRight = g.optionLeft + listW
		middle = m.settingRows(catalog, g, listW, true)
		entry := catalog.options[catalog.selected]
		editor := p
		if catalog == p {
			editor = &popup{}
			m.pluginDetail(editor, plugins, entry, "enabled")
		} else {
			i := catalog.selected - g.first
			middle[i] = bold(ansi.Strip(middle[i]), t.Accent)
		}
		detail := editor.settingsWindow(bw, 3, settingSwitchRoom(height))
		detail.active = catalog != p
		detail.optionLeft = g.optionRight + 3
		right = m.pluginSettingRows(editor, entry, &detail, width, height)
		if detail.active {
			g = detail
		} else {
			g.pluginRows, g.previewLeft = detail.pluginRows, detail.optionLeft
			g.previewPlugin = &catalog.options[catalog.selected]
		}
	} else {
		room := height
		if usage != nil || plugins != nil && (plugins.list != nil || p.options[0].value == "refresh") {
			room = settingSwitchRoom(height)
		}
		g = p.settingsWindow(bw, 3, room)
		g.optionLeft = 3
		right = m.settingEditor(p, &g, w, inner, height)
	}
	g.settingGroups = hits
	// The frame's top border replaces rows[0], so the tabs are its first row.
	rows := []string{"", body(m.filterRow(tabs, p.settings.group, -1)), rule}
	for i := range height {
		row := rowAt(right, i)
		if catalog != nil {
			row = fit(rowAt(middle, i), listW) + paint(" │ ", t.Border) + row
		}
		rows = append(rows, body(row))
	}
	rows = append(rows, rule, body(paint(help, t.Muted)), "")
	g.h = len(rows)
	return frame.Outline("popup", rows, bw, true, title, t), g
}

// settingRows draws exactly the selectable rows described by the hit box.
// Like the model picker, the cursor is a gutter and a row background, and
// the applied choice keeps its own check at the right edge.
func (m *Model) settingRows(p *popup, g popupGeom, width int, inline bool) []string {
	t := m.opts.Theme
	rows := make([]string, g.rows)
	for i, o := range p.options[g.first : g.first+g.rows] {
		tail := ""
		if o.current {
			tail = paint(" ✓", t.Accent)
		}
		space := max(0, width-2-ansi.StringWidth(tail))
		label := o.label
		if inline {
			value := ansi.Truncate(line(o.detail), max(space/2, space-ansi.StringWidth(label)-1), "…")
			label = clip(label, space-ansi.StringWidth(value)-1) + " " + value
		}
		content := clip(label, space) + tail
		if g.active && g.first+i == p.selected {
			rows[i] = render.ActiveSessionRow(content, width, t)
		} else {
			rows[i] = clip("  "+content, width)
		}
	}
	return rows
}

// A preview, when present, is outside the editor's mouse target.
func (m *Model) settingEditor(p *popup, g *popupGeom, w, width, height int) []string {
	t := m.opts.Theme
	listW := width
	var preview []string
	switch page := p.stash.(type) {
	case *usagePage:
		g.optionRight = g.optionLeft + width
		g.pluginRows = p.options[g.first : g.first+g.rows]
		rows := m.settingRows(p, *g, width, true)
		if height >= 7 {
			rows = append(rows, paint(strings.Repeat("─", width), t.Border))
		}
		o := p.options[p.selected]
		return m.settingSwitchDetails(rows, m.usageScope(o, width), o.hint, width, height)
	case *pluginsPage:
		var entry option
		if page.list != nil {
			entry = page.list.options[page.list.selected]
		}
		return m.pluginSettingRows(p, entry, g, width, height)
	case nil, *terminalPage:
		if width >= 46 && p.settings.group == "appearance" {
			listW = 22
			preview = m.settingDetails(p.options[p.selected], width-listW-3, height)
			break
		}
		g.optionRight = g.optionLeft + width
		rows := m.settingRows(p, *g, width, true)
		rows = paintWrapped(append(rows, ""), p.options[p.selected].hint, width, t.Muted)
		if p.settings.group == "terminal" {
			rows = append(rows, paint(m.keyLabel("mogu.terminal.toggle")+m.tr(" show/hide terminal", " 显示/隐藏终端"), t.Muted))
		}
		return rows
	case *themePage:
		if width >= 39 {
			listW = max(20, width/2)
			preview = m.themeSample()
		}
	case *dashboardPage:
		if width >= 36 {
			listW = min(26, max(21, width/2))
			preview = m.dashboardSample(page, w, width-listW-3, height)
		}
	}
	g.optionRight = g.optionLeft + listW
	rows := m.settingRows(p, *g, listW, false)
	if preview != nil {
		rows = append(rows, make([]string, height-len(rows))...)
		for i, row := range rows {
			rows[i] = fit(row, listW) + paint(" │ ", t.Border) + rowAt(preview, i)
		}
	}
	return rows
}

func (m *Model) settingsHelp(p *popup, width int) string {
	const tabKey = "tab"
	const tabPrefix = tabKey + " · "
	value := p.options[p.selected].value
	cancel := m.keyLabel("tui.select.cancel")
	help := p.help
	switch page := p.stash.(type) {
	case *pluginsPage:
		help = m.pluginSettingsHelp(p, page)
	case *usagePage:
		help = m.tr("r refresh", "r 刷新")
		if page.busy {
			help = m.tr("Syncing…", "同步中…")
		} else if o := p.options[p.selected]; !o.disabled && value != "refresh" {
			_, local := o.data.(proto.PluginWidget)
			if page.target != "" || local {
				help = m.keyLabel("tui.select.confirm") + m.tr(" switch · ", " 切换 · ") + help
			}
		}
		help += " · " + cancel + m.tr(" close", " 关闭")
	case *dashboardPage:
		if ansi.StringWidth(tabPrefix+help) > width {
			help = m.tr("^S save · ", "^S 保存 · ") + cancel + m.tr(" close", " 关闭")
		}
	case nil, *terminalPage:
		act := m.tr("switch", "切换")
		if value == "theme" || value == "daemon" {
			act = m.tr("open", "打开")
		} else if isTerminalSizeSetting(value) {
			act = "+5% · [ ] -/+5%"
		}
		help = m.keyLabel("tui.select.confirm") + " " + act + " · " + cancel + m.tr(" close", " 关闭")
	}
	// Keep group navigation discoverable even when the full action list
	// cannot fit beside it. The first action includes ^S on Dashboard.
	if ansi.StringWidth(tabPrefix+help) > width {
		help, _, _ = strings.Cut(help, " · ")
		if ansi.StringWidth(tabPrefix+help) > width {
			return tabKey
		}
	}
	groups := m.tr("←→/tab group · ", "←→/tab 分组 · ")
	if settingDetail(p) {
		groups = m.tr("← back · →/tab group · ", "← 返回 · →/tab 分组 · ")
	}
	for _, group := range []string{groups, m.tr("tab group · ", "tab 分组 · "), tabPrefix} {
		if ansi.StringWidth(group+help) <= width {
			help = group + help
			break
		}
	}
	move := m.selectionMoveKeys() + m.tr(" select · ", " 选择 · ")
	if ansi.StringWidth(move+help) <= width {
		return move + help
	}
	return help
}
