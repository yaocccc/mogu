package tui

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/render/frame"
)

// A panel is a snapshot. The list and the selected item's preview scroll
// independently, whether displayed side by side or one at a time.
type pluginPanel struct {
	tabs            []proto.PluginPanelTab
	group, selected int
	detail          bool // keyboard focus
	top, detailTop  int
	width, height   int
	blocks, preview []string
	hits            []filterTab

	// nil shows the original group, including its summary. A non-nil
	// slice holds just the matches, in document order (possibly none).
	filtered                []proto.PluginPanelItem
	savedSelected, savedTop int
}

func (m *Model) openPluginPanel(t *tab, doc *proto.PluginPanel) {
	if len(doc.Tabs) == 0 || m.conn == nil || m.top() != nil || t.ask != nil || t.footer.pinned ||
		m.form != nil || m.picker != nil || m.sideFocus || m.terminalVisible() || m.inspectorFullscreen() {
		return
	}
	p := newPopup(kindText, line(doc.Title))
	p.session, p.panel = t.session, &pluginPanel{tabs: doc.Tabs}
	p.change = func(_ *Model, p *popup) tea.Cmd {
		// Both IME commits and terminal pastes go through the popup editor.
		text := p.edit.Value()
		query := panelSearchText(text)
		if query != text {
			p.edit.SetValue(query)
		}
		p.panel.filter(query)
		return nil
	}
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
	if d.filtered != nil {
		return d.filtered
	}
	return d.tabs[d.group].Items
}

func panelSearchText(s string) string {
	return strings.ReplaceAll(render.Clean(s), "\n", " ")
}

func panelItemMatches(item proto.PluginPanelItem, query string) bool {
	contains := func(s string) bool {
		return strings.Contains(strings.ToLower(panelSearchText(s)), query)
	}
	if contains(item.Title) || contains(item.Value) {
		return true
	}
	for _, block := range item.Detail {
		if contains(block.Text) {
			return true
		}
		for _, row := range block.Rows {
			if slices.ContainsFunc(row, contains) {
				return true
			}
		}
	}
	return false
}

func (d *pluginPanel) filter(query string) {
	if d.filtered == nil {
		d.savedSelected, d.savedTop = d.selected, d.top
	}
	// Even index zero can now point at a different item.
	d.preview, d.detailTop, d.blocks = nil, 0, nil
	if query == "" {
		d.filtered = nil
		d.selected, d.top = d.savedSelected, d.savedTop
		return
	}
	d.selected, d.top = 0, 0
	d.filtered = []proto.PluginPanelItem{}
	query = strings.ToLower(query)
	for _, item := range d.tabs[d.group].Items {
		if panelItemMatches(item, query) {
			d.filtered = append(d.filtered, item)
		}
	}
}

func (p *popup) switchPanelGroup(i int) {
	d := p.panel
	if i != d.group {
		p.hasEdit = false
		p.edit.SetValue("")
		*d = pluginPanel{tabs: d.tabs, group: i, width: d.width, height: d.height}
	}
}

func (d *pluginPanel) split() bool {
	// Leave at least 20 cells for the list and 37 for the preview.
	return d.width >= 60 && len(d.items()) > 0
}

func (d *pluginPanel) listWidth() int {
	if d.split() {
		return d.width / 3
	}
	return d.width
}

func (d *pluginPanel) selectItem(i int) {
	if i != d.selected {
		d.selected, d.detailTop, d.preview = i, 0, nil
	}
}

// Scrolling can leave the entire list below the viewport. As soon as any
// items are visible, keep the selection within the visible portion.
func (d *pluginPanel) scrollList(delta int) {
	n := len(d.items())
	height := max(1, d.height)
	d.top = max(0, min(d.top+delta, len(d.blocks)+n-height))
	if n > 0 {
		first := d.top - len(d.blocks)
		d.selectItem(max(0, first, min(d.selected, first+height-1)))
	}
}

func (d *pluginPanel) scrollDetail(delta int) {
	d.detailTop = max(0, min(d.detailTop+delta, len(d.preview)-d.height))
}

func (d *pluginPanel) move(delta int) {
	if d.detail {
		d.scrollDetail(delta)
		return
	}
	n := len(d.items())
	if n == 0 || len(d.blocks) >= d.top+d.height || d.selected == 0 && delta < 0 {
		d.scrollList(delta)
		return
	}
	d.selectItem(max(0, min(n-1, d.selected+delta)))
	row := len(d.blocks) + d.selected
	d.top = max(row-d.height+1, min(d.top, row))
}

func (m *Model) pluginPanelKey(p *popup, k tea.KeyPressMsg, ch string) tea.Cmd {
	d := p.panel
	match := m.opts.Keys.Matcher(ch)
	confirm := match("tui.select.confirm") || match("tui.input.submit")
	cancel := match("tui.select.cancel")
	switch {
	case d.detail && (cancel || ch == "left" || ch == "backspace"):
		d.detail, d.detailTop = false, 0
	case cancel:
		if !p.hasEdit && d.filtered == nil {
			return m.closePopup(p)
		}
		p.hasEdit = false
		p.edit.SetValue("")
		d.filter("")
	case p.hasEdit && confirm:
		p.hasEdit = false
	case p.hasEdit && ch != "tab" && ch != "shift+tab":
		if delta := selectionDelta(match, d.height-1); delta != 0 {
			d.move(delta)
			return nil
		}
		// Strip complete control sequences before the textarea drops ESC
		// and leaves the rest of an IME commit as searchable text.
		action := m.opts.Keys.EditorAction(ch, false)
		if action == "" && k.Text != "" {
			k.Text = panelSearchText(k.Text)
			if k.Text == "" {
				return nil
			}
		}
		return m.editPopup(p, action, k)
	case ch == "right" && d.split() || confirm:
		d.detail = len(d.items()) > 0
	case ch == "left" || ch == "shift+tab":
		p.switchPanelGroup((d.group + len(d.tabs) - 1) % len(d.tabs))
	case ch == "right" || ch == "tab":
		p.switchPanelGroup((d.group + 1) % len(d.tabs))
	case ch == "/" && !d.detail && len(d.tabs[d.group].Items) > 0:
		p.hasEdit = true
	case ch == "home":
		if d.detail {
			d.detailTop = 0
		} else {
			d.top = 0
			d.selectItem(0)
		}
	case ch == "end":
		if d.detail {
			d.scrollDetail(len(d.preview))
		} else {
			d.selectItem(max(0, len(d.items())-1))
			d.scrollList(len(d.blocks) + len(d.items()))
		}
	default:
		if delta := selectionDelta(match, d.height-1); delta != 0 {
			d.move(delta)
		}
	}
	return nil
}

func (p *popup) panelClick(g popupGeom, x, y int) {
	d := p.panel
	if g.editRows > 0 && y == g.editY && !d.detail {
		p.hasEdit = true
		return
	}
	if y == 1 {
		x -= g.optionLeft
		for _, hit := range d.hits {
			if x >= hit.x && x < hit.x+hit.width {
				i, _ := strconv.Atoi(hit.id)
				p.switchPanelGroup(i)
				return
			}
		}
	}
	if x < g.optionLeft || x >= g.optionLeft+d.width || y < g.optionY || y >= g.optionY+g.rows {
		return
	}
	if d.split() && x >= g.previewLeft {
		p.hasEdit, d.detail = false, true
	} else if x < g.optionRight && (!d.detail || d.split()) {
		i := d.top + y - g.optionY - len(d.blocks)
		if i >= 0 && i < len(d.items()) {
			p.hasEdit = false
			d.selectItem(i)
			d.detail, d.detailTop = !d.split(), 0
		}
	}
}

func (p *popup) panelWheel(g popupGeom, x, y, delta int) {
	d := p.panel
	if d.split() {
		if y >= g.optionY && y < g.optionY+g.rows && x >= g.optionLeft && x < g.optionLeft+d.width {
			d.detail = x >= g.previewLeft
			if d.detail {
				p.hasEdit = false
			}
		}
		d.move(delta)
	} else if d.detail {
		d.scrollDetail(delta)
	} else {
		d.scrollList(delta)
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
		d.width, d.preview, d.blocks = width, nil, nil
	}
	if d.blocks == nil && d.filtered == nil {
		d.blocks = m.panelBlocks(d.tabs[d.group].Blocks, d.listWidth())
	}
	g.optionRight = g.optionLeft + d.listWidth()
	items := d.items()
	// A resize can reflow the summary above the selected item. At the
	// first item, allow scrolling all the way up through that summary.
	if len(items) > 0 {
		row := len(d.blocks) + d.selected
		d.top = min(d.top, row)
		if d.selected > 0 {
			d.top = max(row-d.height+1, d.top)
		}
	}
	d.scrollList(0)
	divider := ""
	detailWidth := width
	if d.split() {
		divider = paint(" │ ", th.Border)
		if d.detail {
			divider = bold(" ┃ ", th.Accent)
		}
		g.previewLeft = g.optionRight + 3
		detailWidth = width - (g.previewLeft - g.optionLeft)
	}
	if d.detail || d.split() {
		if d.preview == nil {
			item := items[d.selected]
			d.preview = m.panelBlocks([]proto.PluginPanelBlock{{Kind: "heading", Text: item.Title}}, detailWidth)
			if item.Value != "" {
				d.preview = paintWrapped(d.preview, item.Value, detailWidth, th.Muted)
			}
			d.preview = append(d.preview, m.panelBlocks(item.Detail, detailWidth)...)
		}
		d.scrollDetail(0)
	}
	for i := range d.height {
		s := rowAt(d.preview, d.detailTop+i)
		if d.split() {
			s = fit(m.pluginPanelRow(d, i), d.listWidth()) + divider + s
		} else if !d.detail {
			s = m.pluginPanelRow(d, i)
		}
		rows = append(rows, body(s))
	}
	if height >= 9 {
		rows = append(rows, rule)
	}
	help := m.pluginPanelHelp(p)
	rows = append(rows, body(paint(help, th.Muted)), "")
	if p.hasEdit || d.filtered != nil {
		// Reuse the top rule (or footer on short screens) so entering
		// search never pushes the selected row out of the viewport.
		g.editY = height - 2
		if height >= 9 {
			g.editY = 2
		}
		rows[g.editY] = body(m.panelSearchRow(p, &g))
	}
	title := ansi.Truncate(p.title, bw-5, "…")
	return frame.Outline("popup", rows, bw, true, title, th), g
}

func (m *Model) pluginPanelRow(d *pluginPanel, i int) string {
	th, width := m.opts.Theme, d.listWidth()
	row := d.top + i
	j := row - len(d.blocks)
	if j < 0 {
		return d.blocks[row]
	}
	if j >= len(d.items()) {
		if i == 0 && len(d.blocks) == 0 && len(d.items()) == 0 {
			if d.filtered != nil {
				return paint(m.tr("No matches", "无匹配项"), th.Muted)
			}
			return paint(m.tr("No content", "暂无内容"), th.Muted)
		}
		return ""
	}
	item := d.items()[j]
	value := ansi.Truncate(line(item.Value), (width-2)/2, "…")
	if value != "" && width >= 8 {
		value = " " + value
	}
	label := clip(line(item.Title), width-2-ansi.StringWidth(value))
	if j == d.selected {
		return render.ActiveSessionRow(label+value, width, th)
	}
	return "  " + paint(label, th.Text) + paint(value, th.Muted)
}

func (m *Model) panelSearchRow(p *popup, g *popupGeom) string {
	d, th := p.panel, m.opts.Theme
	count := fmt.Sprintf(" %d/%d", len(d.items()), len(d.tabs[d.group].Items))
	label := m.tr("Search: ", "搜索: ")
	if ansi.StringWidth(label)+len(count)+8 > d.width {
		label = "/ "
	}
	if len(count)+3 > d.width {
		count = ""
	}
	g.editX, g.editRows = g.optionLeft+ansi.StringWidth(label), 1
	g.editW, g.editable = d.width-ansi.StringWidth(label)-len(count), p.hasEdit
	var query string
	if p.hasEdit {
		p.edit.Area.SetStyles(m.editorStyles())
		p.edit.Resize(g.editW, 1)
		query = fit(p.edit.View(), g.editW)
	} else {
		query = clip(p.edit.Value(), g.editW)
	}
	return paint(label, th.Accent) + query + paint(count, th.Muted)
}

func (m *Model) pluginPanelHelp(p *popup) string {
	d := p.panel
	top, total := d.top, len(d.blocks)+len(d.items())
	if d.detail {
		top, total = d.detailTop, len(d.preview)
	}
	pos := ""
	if total > d.height {
		pos = fmt.Sprintf(" %d/%d", top+d.height, total)
	}
	cancel := m.keyLabel("tui.select.cancel")
	action := cancel + m.tr(" close", " 关闭")
	if p.hasEdit || d.filtered != nil {
		action = cancel + m.tr(" clear", " 清除")
	}
	search := ""
	if !d.detail && !p.hasEdit && len(d.tabs[d.group].Items) > 0 {
		search = m.tr("/ search · ", "/ 搜索 · ")
	}
	groups := ""
	if len(d.tabs) > 1 {
		groups = m.tr("←→/tab group · ", "←→/tab 分组 · ")
	}
	if p.hasEdit {
		action, groups = m.popupConfirmKey()+m.tr(" done · ", " 完成 · ")+action, ""
	} else if d.detail {
		action, groups = "←/"+cancel+m.tr(" back", " 返回"), ""
	} else if d.split() {
		if len(d.tabs) > 1 {
			groups = m.tr("tab group · ", "tab 分组 · ")
		}
		action = m.popupConfirmKey() + m.tr("/→ details · ", "/→ 详情 · ") + action
	} else if len(d.items()) > 0 {
		action = m.popupConfirmKey() + m.tr(" open · ", " 打开 · ") + action
	}
	move := m.selectionMoveKeys() + m.tr(" scroll · ", " 滚动 · ")
	space := d.width - len(pos)
	short := cancel
	if p.hasEdit || !d.detail && len(d.items()) > 0 {
		short = m.popupConfirmKey() + " · " + short
	}
	if groups != "" {
		short = "tab · " + short
	}
	for _, help := range []string{
		groups + move + search + action, groups + search + action,
		search + action, search + short, search + cancel,
	} {
		if ansi.StringWidth(help) <= space {
			return fit(help, space) + pos
		}
	}
	if search != "" {
		return "/ · " + cancel
	}
	return cancel
}

func (m *Model) panelBlocks(blocks []proto.PluginPanelBlock, width int) []string {
	th := m.opts.Theme
	rows := make([]string, 0, len(blocks))
	for _, b := range blocks {
		switch b.Kind {
		case "heading", "text":
			heading := b.Kind == "heading"
			if heading && len(rows) > 0 {
				rows = append(rows, "")
			}
			lines := wrapText(b.Text, width)
			rows = append(rows, render.PluginInlineRows(b.Text, b.Spans, lines, th, heading)...)
		case "meter":
			v := max(0, min(1, b.Value))
			pct := fmt.Sprintf("%.0f%%", 100*v)
			label := line(b.Text)
			if ansi.StringWidth(label)+len(pct)+8 > width {
				rows = append(rows, render.PluginInlineRows(b.Text, b.Spans, wrapText(label, width), th, false)...)
				label = ""
			} else if label != "" {
				label = render.PluginInlineRows(b.Text, b.Spans, []string{label}, th, false)[0] + " "
			}
			cells := max(0, width-ansi.StringWidth(label)-len(pct)-1)
			filled := int(math.Round(float64(cells) * v))
			rail := paint(strings.Repeat("━", filled), th.Accent) + paint(strings.Repeat("─", cells-filled), th.Border)
			rows = append(rows, label+rail+paint(" "+pct, th.Text))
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
