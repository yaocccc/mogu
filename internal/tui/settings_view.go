package tui

import (
	"cmp"
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/render/frame"
)

// Only the available space and the main menu determine the frame. Opening a
// section replaces the right column, not the menu or its scroll position.
func (m *Model) renderSettings(p *popup, w, avail int) ([]string, popupGeom) {
	nav := cmp.Or(p.settingsNav, p)
	bw := min(100, w-2)
	inner := bw - 6 // frame and two cells of padding on either side
	height := min(settingDetailRows, avail-6)
	wide := w >= 60 && avail >= 12
	plugins, _ := p.stash.(*pluginsPage)
	var catalog *popup
	leftW := inner / 3
	if wide {
		menuW := 0
		for _, o := range nav.options {
			menuW = max(menuW, 2+ansi.StringWidth(o.label))
		}
		leftW = max(leftW, menuW)
		if plugins != nil && p.options[0].value != "refresh" && inner-leftW-3 >= 36 {
			// Keep the usual breakpoint but give unused menu space to the
			// catalog and details when both are visible.
			catalog = cmp.Or(plugins.list, p)
			leftW = menuW
		}
	}
	rightW := inner - leftW - 3
	t := m.opts.Theme
	body := func(s string) string { return "  " + fit(s, inner) + "  " }
	split := func(left, right string) string {
		return fit(left, leftW) + paint(" │ ", t.Border) + fit(right, rightW)
	}
	header := func(label string, list *popup, width int) string {
		count := fmt.Sprintf("%d/%d", list.selected+1, len(list.options))
		return clip(bold(label, t.Accent), width-len(count)-1) + " " + paint(count, t.Muted)
	}
	title := header(p.title, p, inner)
	help := m.settingsHelp(p, inner)
	g := nav.settingsWindow(bw, 3, height)
	var left, middle, right []string
	listW := max(15, (rightW-3)*2/5) // at least 15 cells for IDs and 18 for controls
	if wide {
		left = m.settingRows(nav, g, leftW, false)
		heading := paint(m.tr("Current value", "当前值"), t.Muted)
		if p != nav {
			// Keep the menu anchor, but reserve the filled selection for the editor.
			i := nav.selected - g.first
			left[i] = bold(ansi.Strip(left[i]), t.Accent)
			label := nav.options[nav.selected].label
			switch {
			case catalog != nil:
				name := catalog.options[catalog.selected].label
				width := rightW - listW - 3
				title := clip(bold(name, t.Accent), width)
				if catalog != p && len(p.options) > pluginSwitchRoom(height) {
					title = header(name, p, width)
				}
				heading = header(label, catalog, listW) + paint(" │ ", t.Border) + title
			case plugins != nil && plugins.list != nil:
				heading = header(p.title, p, rightW)
			default:
				heading = header(label, p, rightW)
			}
		}
		title = split(header(m.tr("Settings", "设置"), nav, leftW), heading)
		g.optionRight = 3 + leftW
	}
	if catalog != nil {
		// Both columns share the catalog's viewport while focus moves between
		// them. Daemon switches also accept direct clicks from the catalog.
		x := g.optionRight + 3
		g = catalog.settingsWindow(bw, 3, height)
		g.optionLeft = x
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
		width := rightW - listW - 3
		detail := editor.settingsWindow(bw, 3, pluginSwitchRoom(height))
		detail.active = catalog != p
		detail.optionLeft = g.optionRight + 3
		right = m.pluginSettingRows(editor, entry, &detail, width, height)
		if detail.active {
			g = detail
		} else {
			g.pluginRows, g.previewLeft = detail.pluginRows, detail.optionLeft
			g.previewPlugin = &catalog.options[catalog.selected]
		}
	} else if p != nav {
		// On narrow screens edit in place across the same frame.
		x, width := 3, inner
		if wide {
			x, width = g.optionRight+3, rightW
		}
		room := height
		if plugins != nil && (plugins.list != nil || p.options[0].value == "refresh") {
			room = pluginSwitchRoom(height)
		}
		g = p.settingsWindow(bw, 3, room)
		g.optionLeft = x
		right = m.settingEditor(p, &g, w, width, height)
	} else if wide {
		right = m.settingDetails(p.options[p.selected], rightW, height)
	} else {
		right = m.settingRows(p, g, inner, true)
	}
	rule := body(paint(strings.Repeat("─", inner), t.Border))
	rows := []string{"", body(title), rule}
	for i := range height {
		row := rowAt(right, i)
		if catalog != nil {
			row = fit(rowAt(middle, i), listW) + paint(" │ ", t.Border) + row
		}
		if wide {
			row = split(rowAt(left, i), row)
		}
		rows = append(rows, body(row))
	}
	rows = append(rows, rule, body(paint(help, t.Muted)), "")
	g.h = len(rows)
	return frame.Outline("popup", rows, bw, true, "", t), g
}

// settingRows draws exactly the selectable rows described by the hit box.
func (m *Model) settingRows(p *popup, g popupGeom, width int, inline bool) []string {
	t := m.opts.Theme
	selected := lipgloss.NewStyle().Bold(true)
	if t.Accent != "" {
		selected = selected.Foreground(lipgloss.Color(t.Accent))
	}
	if t.UserBackground != "" {
		selected = selected.Background(lipgloss.Color(t.UserBackground))
	}
	rows := make([]string, g.rows)
	for i, o := range p.options[g.first : g.first+g.rows] {
		active := g.active && g.first+i == p.selected
		label := render.Variant(active, "▸ ", "  ") + o.label
		if o.current {
			label += " ✓"
		}
		if inline {
			value := ansi.Truncate(line(o.detail), max(width/2, width-ansi.StringWidth(label)-1), "…")
			label = clip(label, width-ansi.StringWidth(value)-1) + " " + value
		}
		rows[i] = clip(label, width)
		if active {
			rows[i] = selected.Render(rows[i])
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
	case *pluginsPage:
		var entry option
		if page.list != nil {
			entry = page.list.options[page.list.selected]
		}
		return m.pluginSettingRows(p, entry, g, width, height)
	case *terminalPage:
		g.optionRight = g.optionLeft + width
		rows := m.settingRows(p, *g, width, true)
		return paintWrapped(append(rows, ""), p.options[p.selected].hint, width, t.Muted)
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
	value := p.options[p.selected].value
	cancel := m.keyLabel("tui.select.cancel")
	help := p.help
	switch page := p.stash.(type) {
	case *pluginsPage:
		help = m.pluginSettingsHelp(p, page)
	case *dashboardPage:
		if ansi.StringWidth(help) > width {
			help = m.tr("Ctrl+S save · ", "Ctrl+S 保存 · ") + cancel + m.tr(" back", " 返回")
		}
	case nil, *terminalPage:
		act := m.tr("switch", "切换")
		if value == "theme" || value == "dashboard" || value == "plugins" || value == "terminal" {
			act = m.tr("open", "打开")
		} else if isTerminalSizeSetting(value) {
			act = "+5%  ·  [ ] -/+5%"
		}
		help = m.keyLabel("tui.select.confirm") + " " + act + "  ·  " + cancel + render.Variant(p.settingsNav != nil, m.tr(" back", " 返回"), m.tr(" close", " 关闭"))
	}
	move := m.keyLabel("tui.select.up") + "/" + m.keyLabel("tui.select.down") + m.tr(" select", " 选择") + "  ·  "
	if levels := m.tr("←/→ back/open  ·  ", "←/→ 返回/进入  ·  "); ansi.StringWidth(move+levels+help) <= width {
		return move + levels + help
	}
	if ansi.StringWidth(move+help) <= width {
		return move + help
	}
	return help
}
