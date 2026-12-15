package tui

import (
	"cmp"
	"fmt"
	"math"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/render/frame"
)

// A panel is a snapshot, not an interactive plugin. Only the summary (or
// detail) needs wrapping; every selectable item occupies one screen row.
type pluginPanel struct {
	tabs            []proto.PluginPanelTab
	group, selected int
	detail          bool
	top, listTop    int
	width, height   int
	blocks          []string
	hits            []filterTab
}

func (m *Model) openPluginPanel(t *tab, doc *proto.PluginPanel) {
	if len(doc.Tabs) == 0 || m.conn == nil || m.top() != nil || t.ask != nil || t.footer.pinned ||
		m.form != nil || m.picker != nil || m.sideFocus || m.terminalVisible() || m.inspectorFullscreen() {
		return
	}
	p := newPopup(kindText, line(doc.Title))
	p.session, p.panel = t.session, &pluginPanel{tabs: doc.Tabs}
	m.push(p)
}

// Leaving the requesting view retires only its panel, not the command's
// ordinary editor result or its draft recovery on disconnect.
func (m *Model) dismissPluginPanel(t *tab) {
	if t.pendingPlugin != nil {
		t.pendingPlugin.action = ""
	}
	if t == m.cur {
		m.dropModals(func(p *popup) bool { return p.panel != nil })
	}
}

func (d *pluginPanel) items() []proto.PluginPanelItem {
	if d.detail {
		return nil
	}
	return d.tabs[d.group].Items
}

func (d *pluginPanel) switchGroup(i int) {
	if i != d.group {
		*d = pluginPanel{tabs: d.tabs, group: i}
	}
}

func (d *pluginPanel) open(i int) {
	if i >= 0 && i < len(d.items()) {
		d.selected, d.listTop = i, d.top
		d.detail, d.top, d.width = true, 0, 0
	}
}

// Scrolling can leave the entire list below the viewport. As soon as any
// items are visible, keep the selection within the visible portion.
func (d *pluginPanel) scroll(delta int) {
	n := len(d.items())
	height := max(1, d.height)
	d.top = max(0, min(d.top+delta, len(d.blocks)+n-height))
	if n > 0 {
		first := d.top - len(d.blocks)
		d.selected = max(0, first, min(d.selected, first+height-1))
	}
}

func (d *pluginPanel) move(delta int) {
	n := len(d.items())
	if n == 0 || len(d.blocks) >= d.top+d.height || d.selected == 0 && delta < 0 {
		d.scroll(delta)
		return
	}
	d.selected = max(0, min(n-1, d.selected+delta))
	row := len(d.blocks) + d.selected
	d.top = max(row-d.height+1, min(d.top, row))
}

func (m *Model) pluginPanelKey(p *popup, ch string) tea.Cmd {
	d := p.panel
	match := m.opts.Keys.Matcher(ch)
	switch {
	case match("tui.select.cancel") || d.detail && ch == "left":
		if !d.detail {
			return m.closePopup(p)
		}
		d.detail, d.top, d.width = false, d.listTop, 0
	case ch == "left" || ch == "shift+tab":
		d.switchGroup((d.group + len(d.tabs) - 1) % len(d.tabs))
	case ch == "right" || ch == "tab":
		d.switchGroup((d.group + 1) % len(d.tabs))
	case match("tui.select.confirm") || match("tui.input.submit"):
		d.open(d.selected)
	case ch == "home":
		d.top = 0
		if !d.detail {
			d.selected = 0
		}
	case ch == "end":
		if !d.detail {
			d.selected = max(0, len(d.items())-1)
		}
		d.scroll(len(d.blocks) + len(d.items()))
	default:
		if delta := selectionDelta(match, d.height-1); delta != 0 {
			d.move(delta)
		}
	}
	return nil
}

func (d *pluginPanel) click(g popupGeom, x, y int) {
	x -= g.optionLeft
	if y == 1 {
		for _, hit := range d.hits {
			if x >= hit.x && x < hit.x+hit.width {
				i, _ := strconv.Atoi(hit.id)
				d.switchGroup(i)
				return
			}
		}
	}
	if x >= 0 && x < d.width && y >= g.optionY && y < g.optionY+d.height {
		d.open(d.top + y - g.optionY - len(d.blocks))
	}
}

func (m *Model) renderPluginPanel(p *popup, w, avail int) ([]string, popupGeom) {
	d, th := p.panel, m.opts.Theme
	bw, height := min(100, w), min(24, avail)
	if bw < 8 || height < 5 {
		return []string{clip(p.title, w)}, popupGeom{w: w, h: 1}
	}
	pad := " "
	if w >= 60 {
		bw, pad = min(100, w-2), "  "
	}
	width := bw - 2 - 2*len(pad)
	body := func(s string) string { return pad + fit(s, width) + pad }
	g := popupGeom{w: bw, h: height, active: true, optionLeft: 1 + len(pad)}
	groups := make([]pickerFilter, len(d.tabs))
	for i, tab := range d.tabs {
		groups[i] = pickerFilter{strconv.Itoa(i), cmp.Or(line(tab.Title), strconv.Itoa(i+1))}
	}
	active := groups[d.group].id
	d.hits = filterTabs(groups, active, width)
	rows := []string{"", body(m.filterRow(d.hits, active, -1))}
	rule := body(paint(strings.Repeat("─", width), th.Border))
	if height >= 9 {
		rows = append(rows, rule)
	}
	g.optionY, g.rows = len(rows), height-2*len(rows)
	d.height = g.rows
	if d.width != width {
		d.width = width
		tab := d.tabs[d.group]
		if d.detail {
			item := tab.Items[d.selected]
			d.blocks = m.panelBlocks([]proto.PluginPanelBlock{{Kind: "heading", Text: item.Title}}, width)
			if item.Value != "" {
				d.blocks = paintWrapped(d.blocks, item.Value, width, th.Muted)
			}
			d.blocks = append(d.blocks, m.panelBlocks(item.Detail, width)...)
		} else {
			d.blocks = m.panelBlocks(tab.Blocks, width)
		}
	}
	items := d.items()
	total := len(d.blocks) + len(items)
	// A resize can reflow the summary above the selected item.
	if d.selected > 0 && len(items) > 0 {
		row := len(d.blocks) + d.selected
		d.top = max(row-d.height+1, min(d.top, row))
	}
	d.scroll(0)
	for i := range d.height {
		row := d.top + i
		s := rowAt(d.blocks, row)
		if j := row - len(d.blocks); j >= 0 && j < len(items) {
			item := items[j]
			value := ansi.Truncate(line(item.Value), (width-2)/2, "…")
			if value != "" && width >= 8 {
				value = " " + value
			}
			label := clip(line(item.Title), width-2-ansi.StringWidth(value))
			if j == d.selected {
				s = render.ActiveSessionRow(label+value, width, th)
			} else {
				s = "  " + paint(label, th.Text) + paint(value, th.Muted)
			}
		} else if total == 0 && i == 0 {
			s = paint(m.tr("No content", "暂无内容"), th.Muted)
		}
		rows = append(rows, body(s))
	}
	if height >= 9 {
		rows = append(rows, rule)
	}
	help := m.pluginPanelHelp(d, width, total)
	rows = append(rows, body(paint(help, th.Muted)), "")
	title := ansi.Truncate(p.title, bw-5, "…")
	return frame.Outline("popup", rows, bw, true, title, th), g
}

func (m *Model) pluginPanelHelp(d *pluginPanel, width, total int) string {
	pos := ""
	if total > d.height {
		pos = fmt.Sprintf(" %d/%d", d.top+d.height, total)
	}
	cancel := m.keyLabel("tui.select.cancel")
	action := cancel + m.tr(" close", " 关闭")
	groups := ""
	if len(d.tabs) > 1 {
		groups = m.tr("←→/tab group · ", "←→/tab 分组 · ")
	}
	if d.detail {
		action, groups = "←/"+cancel+m.tr(" back", " 返回"), ""
	} else if len(d.items()) > 0 {
		action = m.popupConfirmKey() + m.tr(" open · ", " 打开 · ") + action
	}
	move := m.selectionMoveKeys() + m.tr(" scroll · ", " 滚动 · ")
	space := width - len(pos)
	short := cancel
	if !d.detail && len(d.items()) > 0 {
		short = m.popupConfirmKey() + " · " + short
	}
	if groups != "" {
		short = "tab · " + short
	}
	for _, help := range []string{groups + move + action, groups + action, action, short, cancel} {
		if ansi.StringWidth(help) <= space {
			return fit(help, space) + pos
		}
	}
	return cancel
}

func (m *Model) panelBlocks(blocks []proto.PluginPanelBlock, width int) []string {
	th := m.opts.Theme
	var rows []string
	for _, b := range blocks {
		switch b.Kind {
		case "heading":
			if len(rows) > 0 {
				rows = append(rows, "")
			}
			for _, s := range wrapText(b.Text, width) {
				rows = append(rows, bold(s, th.Accent))
			}
		case "text":
			rows = paintWrapped(rows, b.Text, width, th.Text)
		case "meter":
			v := max(0, min(1, b.Value))
			pct := fmt.Sprintf("%.0f%%", 100*v)
			label := line(b.Text)
			if ansi.StringWidth(label)+len(pct)+8 > width {
				rows = paintWrapped(rows, label, width, th.Text)
				label = ""
			} else if label != "" {
				label += " "
			}
			cells := max(0, width-ansi.StringWidth(label)-len(pct)-1)
			filled := int(math.Round(float64(cells) * v))
			rail := paint(strings.Repeat("━", filled), th.Accent) + paint(strings.Repeat("─", cells-filled), th.Border)
			rows = append(rows, paint(label, th.Text)+rail+paint(" "+pct, th.Text))
		case "table":
			rows = append(rows, m.panelTable(b.Rows, width)...)
		}
	}
	return rows
}

// Wrap within columns. If even short labels would become vertical text,
// stack each record under its column labels instead of dropping columns.
func (m *Model) panelTable(table [][]string, width int) []string {
	th := m.opts.Theme
	cols := 0
	for _, row := range table {
		cols = max(cols, len(row))
	}
	if cols == 0 {
		return nil
	}
	var rows []string
	cell := (width - (cols-1)*3) / cols
	if cell < 5 {
		if len(table) == 1 {
			for _, label := range table[0] {
				rows = paintWrapped(rows, label, width, th.Accent)
			}
		}
		for _, row := range table[1:] {
			for i, value := range row {
				rows = paintWrapped(rows, rowAt(table[0], i), width, th.Accent)
				rows = paintWrapped(rows, value, width, th.Text)
			}
			rows = append(rows, "")
		}
		return rows
	}
	for i, row := range table {
		cells := make([][]string, cols)
		height := 1
		for j, value := range row {
			cells[j] = wrapText(value, cell)
			height = max(height, len(cells[j]))
		}
		for y := range height {
			parts := make([]string, cols)
			for j, lines := range cells {
				parts[j] = fit(rowAt(lines, y), cell)
			}
			s := strings.Join(parts, " │ ")
			if i == 0 {
				rows = append(rows, bold(s, th.Accent))
			} else {
				rows = append(rows, paint(s, th.Text))
			}
		}
		if i == 0 {
			rows = append(rows, paint(strings.Repeat("─", width), th.Border))
		}
	}
	return rows
}
