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
	remote, _ := p.stash.(*daemonSettingsPage)
	var title string
	if remote != nil {
		// Keep the target visible even when a click acts on an unselected row.
		title = m.settingsHost()
		need := ansi.StringWidth(title) + 5 // frame.Outline adds "╭─ " and " ╮"
		remote.target = ""
		switch {
		case title == "":
			title = m.tr("Unknown daemon", "未知 daemon")
		case need > w-2:
			title = m.tr("Enlarge for daemon name", "放大窗口以显示主机名")
		default:
			bw = max(bw, need)
			remote.target = title
		}
	}
	inner := bw - 6 // frame and two cells of padding on either side
	height := min(settingDetailRows, avail-6)
	wide := w >= 60 && avail >= 12
	plugins, _ := p.stash.(*pluginsPage)
	var catalog *popup
	if wide && plugins != nil && p.options[0].value != "refresh" {
		catalog = cmp.Or(plugins.list, p)
	} else if wide && remote != nil && remote.backend != nil {
		list := cmp.Or(remote.backend.list, p)
		if _, ok := list.options[list.selected].data.(proto.BackendToolSettings); ok {
			catalog = list
		}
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
			editor = &popup{stash: p.stash}
			if plugins != nil {
				m.pluginDetail(editor, plugins, entry, "enabled")
			} else {
				m.backendToolDetail(editor, &backendToolsState{}, entry.data.(proto.BackendToolSettings), entry.label)
			}
		} else {
			i := catalog.selected - g.first
			label := ansi.Strip(middle[i])
			if remote != nil {
				label = "› " + strings.TrimPrefix(label, "  ")
			}
			middle[i] = bold(label, t.Accent)
		}
		detail := editor.settingsWindow(bw, 3, settingSwitchRoom(height))
		detail.active = catalog != p
		detail.optionLeft = g.optionRight + 3
		if plugins != nil {
			right = m.pluginSettingRows(editor, entry, &detail, width, height)
		} else {
			right = m.settingEditor(editor, &detail, w, width, height)
		}
		if detail.active {
			g = detail
		} else {
			g.pluginRows, g.previewLeft = detail.pluginRows, detail.optionLeft
			g.previewEntry = &catalog.options[catalog.selected]
		}
	} else {
		room := height
		if remote != nil || plugins != nil && (plugins.list != nil || p.options[0].value == "refresh") {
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
		row := render.At(right, i)
		if catalog != nil {
			row = fit(render.At(middle, i), listW) + paint(" │ ", t.Border) + row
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
	case *daemonSettingsPage:
		g.optionRight = g.optionLeft + width
		g.pluginRows = p.options[g.first : g.first+g.rows]
		rows := m.settingRows(p, *g, width, true)
		if height >= 7 {
			rows = append(rows, paint(strings.Repeat("─", width), t.Border))
		}
		o := p.options[p.selected]
		if page.backend != nil {
			hint := m.tr("Next process start only · not running sessions.", "下次启动会话进程时生效，不影响运行中的会话。")
			if ansi.StringWidth(hint) > width {
				hint = m.tr("Next process start only", "下次启动会话进程时生效")
			}
			return m.settingSwitchDetails(rows, o.hint, hint, width, height)
		}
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
			rows[i] = fit(row, listW) + paint(" │ ", t.Border) + render.At(preview, i)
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
	case *daemonSettingsPage:
		help = m.tr("r refresh", "r 刷新")
		if page.busy {
			help = m.tr("Syncing…", "同步中…")
		} else if o := p.options[p.selected]; !o.disabled && value != "refresh" {
			_, local := o.data.(proto.PluginWidget)
			_, instance := o.data.(proto.BackendToolSettings)
			if page.target != "" || local || instance {
				action := m.tr(" switch · ", " 切换 · ")
				if instance {
					action = m.tr(" open · ", " 打开 · ")
				} else if row, ok := o.data.(backendToolRow); ok && row.tool == "" {
					action = m.tr(" enter name · ", " 输入名称 · ")
				}
				help = m.keyLabel("tui.select.confirm") + action + help
			}
		}
		help += " · " + cancel + render.Variant(settingDetail(p), m.tr(" back", " 返回"), m.tr(" close", " 关闭"))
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
