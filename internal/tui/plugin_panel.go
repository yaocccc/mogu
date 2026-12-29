package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/render/frame"
	"github.com/yaocccc/mogu/internal/view"
)

// A panel is a snapshot. The list and the selected item's preview scroll
// independently, whether displayed side by side or one at a time.
type pluginPanel struct {
	tabs                     []view.DisplayTab
	path                     string
	summary                  []view.DisplayBlock
	summaryCounts            map[string]int
	summaryFolds             map[string]bool
	rows, searchable         []view.DisplayRow
	rowKeys                  map[string]bool
	state                    render.DisplayState
	controls, detailControls []render.PluginButton
	focus                    int
	focusPath, focusTab      string    // restored after laying out a refreshed document
	geom                     popupGeom // inspector only
	focused                  bool
	group, selected          int
	detail                   bool // keyboard focus
	top, detailTop           int
	width, height            int
	blocks, preview          []string
	hits                     []filterTab

	blocksSecond, previewSecond int64
	blocksLive, previewLive     []int

	// nil shows the original group, including its summary. A non-nil
	// slice holds just the matches, in document order (possibly none).
	filtered                []view.DisplayRow
	filteredIndex           []int // original positions for response-local preview controls
	savedSelected, savedTop int
}

func (m *Model) canOpenPluginView(t *tab) bool {
	return t == m.cur && !m.hasOverlay() && t.ask == nil && !t.footer.pinned && !m.inspectorFullscreen()
}

func (m *Model) openPluginView(t *tab, doc *view.PluginView, bound bool) bool {
	if doc == nil || len(doc.Blocks) == 0 || (doc.Container != "modal" && doc.Container != "inspector") || !m.canOpenPluginView(t) {
		return false
	}
	p := m.pluginViewPopup(t, doc, bound)
	if p == nil {
		return false
	}
	m.sel = mouseSelection{}
	// A full-width sidebar relinquishes the screen while its view is
	// open. Only an explicit back/close (not a rebind) returns to it.
	if m.sideFocus {
		p.cancel = func(m *Model) tea.Cmd { m.sideFocus = true; return nil }
	}
	if doc.Container == "inspector" {
		m.inspector = toolInspector{tabID: t.id, plugin: p, title: p.title}
		p.panel.focused = true
		m.sideFocus = false
		t.dirty = true
	} else {
		m.push(p)
	}
	return true
}

func (m *Model) pluginViewPopup(t *tab, doc *view.PluginView, bound bool) *popup {
	tabs := []view.DisplayTab{{Blocks: doc.Blocks}}
	if len(doc.Blocks) == 1 && doc.Blocks[0].Kind == "tabs" {
		tabs = doc.Blocks[0].Tabs
		if len(tabs) == 0 {
			return nil
		}
	}
	p := newPopup(kindText, line(doc.Title))
	if bound {
		p.tag = contextHost
	}
	p.session, p.panel = t.session, &pluginPanel{tabs: tabs, group: -1}
	p.switchPanelGroup(0)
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
	return p
}

// Leaving the requesting view retires only its panel, not the command's
// ordinary editor result or its draft recovery on disconnect.
func (m *Model) dismissPluginPanel(t *tab) {
	if t == m.cur {
		m.pluginSeq++
		m.dropModals(func(p *popup) bool { return p.panel != nil || p.tag == contextHost })
		if m.inspector.plugin != nil && m.inspector.named == nil {
			m.closeInspector()
		}
	}
}

func (d *pluginPanel) items() []view.DisplayRow {
	if d.filtered != nil {
		return d.filtered
	}
	return d.rows
}

func panelSearchText(s string) string {
	return strings.ReplaceAll(render.Clean(s), "\n", " ")
}

func (d *pluginPanel) filter(query string) {
	if d.filtered == nil {
		d.savedSelected, d.savedTop = d.selected, d.top
	}
	// Even index zero can now point at a different item.
	d.preview, d.detailTop, d.blocks = nil, 0, nil
	d.controls, d.detailControls, d.focus = nil, nil, 0
	d.focusPath, d.focusTab = "", ""
	if query == "" {
		d.filtered = nil
		d.selected, d.top = d.savedSelected, d.savedTop
		return
	}
	d.selected, d.top = 0, 0
	d.filtered = []view.DisplayRow{}
	d.filteredIndex = nil
	query = strings.ToLower(query)
	for i, item := range d.searchable {
		if render.DisplayRowMatches(item, query) {
			d.filtered = append(d.filtered, item)
			d.filteredIndex = append(d.filteredIndex, i)
		}
	}
}

func (p *popup) switchPanelGroup(i int) {
	d := p.panel
	if i != d.group {
		p.hasEdit = false
		p.edit.SetValue("")
		*d = pluginPanel{tabs: d.tabs, group: i, width: d.width, height: d.height, focused: d.focused, state: d.state}
		d.path = panelPath(d.tabs[i])
		if panelTabIndex(d.tabs, d.tabs[i]) < 0 {
			d.path = strconv.Itoa(i) // duplicate tabs have local state only
		}
		d.summary = d.tabs[i].Blocks
		d.searchable = searchRows(nil, d.summary)
		d.rowKeys = render.UniqueRowKeys(d.searchable)
		// The browser owns Enter and the arrow keys. Leave earlier
		// folds and tabs in normal block flow so they remain reachable.
		if n := len(d.summary); n > 0 && !slices.ContainsFunc(d.summary[:n-1], func(b view.DisplayBlock) bool {
			return b.Kind == "section" || b.Kind == "tabs"
		}) {
			last := d.summary[n-1]
			if last.Kind == "list" && len(last.Rows) == len(d.searchable) && last.Omitted == 0 &&
				!slices.ContainsFunc(last.Rows, func(r view.DisplayRow) bool { return r.Checked != nil || (!r.Collapsed && len(r.Blocks) == 0) }) {
				d.rows, d.summary = last.Rows, d.summary[:n-1]
			}
		}
	}
}

func panelTabIndex(tabs []view.DisplayTab, tab view.DisplayTab) int {
	idx := -1
	for i, t := range tabs {
		if t.Key == tab.Key && (tab.Key != "" || t.Title == tab.Title) {
			if idx != -1 {
				return -1
			}
			idx = i
		}
	}
	return idx
}

func panelPath(tab view.DisplayTab) string {
	if tab.Key != "" {
		return "tab/" + strconv.Quote(tab.Key)
	}
	return "title/" + strconv.Quote(tab.Title)
}

func panelPreview(item view.DisplayRow) []view.DisplayBlock {
	title := []view.DisplayBlock{{Kind: "heading", Spans: item.Spans}}
	if len(item.Meta) > 0 {
		title = append(title, view.DisplayBlock{Kind: "line", Spans: item.Meta})
	}
	if len(item.Hint) > 0 {
		title = append(title, view.DisplayBlock{Kind: "line", Spans: item.Hint})
	}
	return append(title, item.Blocks...)
}

func (d *pluginPanel) restoreControls(old *pluginPanel) {
	focus, tabKey := old.focusPath, old.focusTab
	b, ok := old.currentControl()
	if ok && old.detail == d.detail {
		focus, tabKey = b.Path, b.Tab
	}
	// Only a matching task path may restore the selection, never a replacement row.
	if old.focus < 0 || b.ChildID != "" {
		d.focus = -1
	}
	if focus == "" && len(old.state.Folds) == 0 && len(old.state.Tabs) == 0 {
		return
	}
	d.state.Folds = make(map[string]bool)
	d.state.Tabs = make(map[string]string)
	keep := func(path, tab string) {
		if path == focus && tab == tabKey {
			d.focusPath, d.focusTab = path, tab
		}
		if tab == "" {
			if expanded, ok := old.state.Folds[path]; ok {
				d.state.Folds[path] = expanded
			}
		} else if old.state.Tabs[path] == tab {
			d.state.Tabs[path] = tab
		}
	}
	for i, tab := range d.tabs {
		if panelTabIndex(old.tabs, tab) < 0 || panelTabIndex(d.tabs, tab) != i {
			continue
		}
		path := panelPath(tab)
		render.StableControls(tab.Blocks, path, keep)
		rows, keys := d.searchable, d.rowKeys
		if i != d.group {
			rows = searchRows(nil, tab.Blocks)
			keys = render.UniqueRowKeys(rows)
		}
		for _, row := range rows {
			if keys[row.Key] {
				render.StableControls(panelPreview(row), path+"/row/"+strconv.Quote(row.Key), keep)
			}
		}
	}
}

// A refresh replaces the document, not the user's editor. Re-run the
// query against the new rows, including the selection Esc returns to.
func (p *popup) restorePanel(prev *popup) {
	d, old := p.panel, prev.panel
	d.focused = old.focused
	tab := old.tabs[old.group]
	defer d.restoreControls(old)
	i := panelTabIndex(d.tabs, tab)
	if i < 0 || panelTabIndex(old.tabs, tab) != old.group {
		return
	}
	p.switchPanelGroup(i)
	p.hasEdit, p.edit = prev.hasEdit, prev.edit
	// Uniqueness is checked across the whole tab, not just the matches.
	restore := func(rows []view.DisplayRow, selected, top int) bool {
		if len(rows) == 0 {
			d.top = top
			return false
		}
		key := rows[selected].Key
		if !old.rowKeys[key] || !d.rowKeys[key] {
			return false
		}
		idx := slices.IndexFunc(d.items(), func(r view.DisplayRow) bool { return r.Key == key })
		if idx < 0 {
			return false
		}
		d.selected, d.top = idx, top
		return true
	}
	if old.filtered != nil {
		restore(old.rows, old.savedSelected, old.savedTop)
		d.filter(p.edit.Value())
	}
	if restore(old.items(), old.selected, old.top) {
		d.detail, d.detailTop = old.detail, old.detailTop
	}
}

// Search across lists even when their enclosing sections are folded.
func searchRows(dst []view.DisplayRow, blocks []view.DisplayBlock) []view.DisplayRow {
	for _, b := range blocks {
		switch b.Kind {
		case "list":
			dst = append(dst, b.Rows...)
		case "section":
			dst = searchRows(dst, b.Blocks)
		}
	}
	return dst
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
		d.selected, d.detailTop, d.preview, d.focus = i, 0, nil, 0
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

func (d *pluginPanel) back() {
	d.detail, d.detailTop, d.focus = false, 0, 0
}

func (m *Model) pluginPanelKey(p *popup, k tea.KeyPressMsg, ch string) tea.Cmd {
	d := p.panel
	match := m.opts.Keys.Matcher(ch)
	confirm := match("tui.select.confirm") || match("tui.input.submit")
	cancel := match("tui.select.cancel")
	switch {
	case d.detail && (cancel || ch == "left" || ch == "backspace"):
		d.back()
	case cancel:
		if !p.hasEdit && d.filtered == nil {
			if p == m.inspector.plugin {
				m.closeInspector()
			}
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
	case (confirm || ch == "space") && d.activateControl():
		return nil
	case ch == "right" && d.split() || confirm:
		d.detail, d.focus = len(d.items()) > 0, 0
	case ch == "left" || ch == "shift+tab":
		p.switchPanelGroup((d.group + len(d.tabs) - 1) % len(d.tabs))
	case ch == "right" || ch == "tab":
		p.switchPanelGroup((d.group + 1) % len(d.tabs))
	case ch == "/" && !d.detail && len(d.searchable) > 0:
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
		if delta := selectionDelta(match, d.height-1); delta != 0 && !d.moveControl(delta) {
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
		if id, ok := filterTabAt(d.hits, x-g.optionLeft); ok {
			i, _ := strconv.Atoi(id)
			p.switchPanelGroup(i)
			return
		}
	}
	if x < g.optionLeft || x >= g.optionLeft+d.width || y < g.optionY || y >= g.optionY+g.rows {
		return
	}
	if b, i, ok := d.controlAt(g, x, y); ok {
		d.detail = d.split() && x >= g.previewLeft || d.detail && !d.split()
		d.focus = i
		p.hasEdit = false
		d.activate(b)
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

func (m *Model) layoutPanelBlocks(d *pluginPanel, width int, now time.Time, summary bool) {
	if d.width != width {
		d.width, d.preview, d.blocks = width, nil, nil
	}
	if d.filtered == nil && (d.blocks == nil || d.blocksSecond != 0 && d.blocksSecond != now.Unix()) {
		var page render.DisplayPage
		if summary {
			page = d.state.Summary(d.summary, d.summaryCounts, m.opts.Theme, d.listWidth(), d.path, now)
		} else {
			page = d.state.Display(d.summary, m.opts.Theme, d.listWidth(), d.path, false, now)
		}
		d.blocksSecond, d.blocksLive = page.LiveSecond, page.LiveRows
		d.blocks, d.controls = localControls(page)
	}
}

func (d *pluginPanel) restoreFocus() {
	if d.focusPath != "" {
		controls, top := d.controls, &d.top
		if d.detail {
			controls, top = d.detailControls, &d.detailTop
		}
		for i, b := range controls {
			if b.Path == d.focusPath && b.Tab == d.focusTab {
				d.focus = i
				*top = max(b.Y-d.height+1, min(*top, b.Y))
				break
			}
		}
		d.focusPath, d.focusTab = "", ""
	}
}

func (m *Model) renderPluginPanel(p *popup, w, avail int) ([]string, popupGeom) {
	d, th := p.panel, m.opts.Theme
	bw, height := min(100, w), min(24, avail)
	pane := p == m.inspector.plugin
	if pane {
		bw, height = w, avail
	}
	if bw < 8 || height < 5 {
		return []string{clip(p.title, w)}, popupGeom{w: w, h: 1}
	}
	pad := " "
	if w >= 60 {
		bw, pad = min(100, w-2), "  "
	}
	width := bw - 2 - 2*len(pad)
	if pane {
		pad = ""
		width = w
		bw = w
	}
	body := func(s string) string { return pad + fit(s, width) + pad }
	g := popupGeom{w: bw, h: height, active: true, optionLeft: 1 + len(pad)}
	if pane {
		g.optionLeft = 0
	}
	groups := make([]pickerFilter, len(d.tabs))
	for i, tab := range d.tabs {
		groups[i] = pickerFilter{strconv.Itoa(i), cmp.Or(line(tab.Title), strconv.Itoa(i+1))}
	}
	active := groups[d.group].id
	d.hits = filterTabs(groups, active, width)
	rows := []string{"", body(m.filterRow(d.hits, active, -1))}
	if len(d.tabs) == 1 && d.tabs[0].Title == "" {
		rows[1] = ""
		d.hits = nil
	}
	rule := body(paint(strings.Repeat("─", width), th.Border))
	if height >= 9 {
		rows = append(rows, rule)
	}
	g.optionY, g.rows = len(rows), height-2*len(rows)
	d.height = g.rows
	now := time.Now().Add(m.skew)
	m.layoutPanelBlocks(d, width, now, false)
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
		divider = render.Variant(d.detail, bold(" ┃ ", th.Accent), paint(" │ ", th.Border))
		g.previewLeft = g.optionRight + 3
		detailWidth = width - (g.previewLeft - g.optionLeft)
	}
	if d.detail || d.split() {
		if d.preview == nil || d.previewSecond != 0 && d.previewSecond != now.Unix() {
			item := items[d.selected]
			key := strconv.Quote(item.Key)
			if !d.rowKeys[item.Key] {
				index := d.selected
				if d.filtered != nil {
					index = d.filteredIndex[index]
				}
				key = strconv.Itoa(index)
			}
			path := d.path + "/row/" + key
			page := d.state.Display(panelPreview(item), th, detailWidth, path, false, now)
			d.previewSecond, d.previewLive = page.LiveSecond, page.LiveRows
			d.preview, d.detailControls = localControls(page)
		}
		d.scrollDetail(0)
	}
	d.restoreFocus()
	if d.filtered == nil && (!d.detail || d.split()) && render.TimerVisible(d.blocksLive, d.top, d.height) ||
		(d.detail || d.split()) && render.TimerVisible(d.previewLive, d.detailTop, d.height) {
		m.lay.pluginTimer = true
	}
	b, show := d.currentControl()
	for i := range d.height {
		s := render.At(d.preview, d.detailTop+i)
		if d.split() {
			s = fit(m.pluginPanelRow(d, i, now), d.listWidth()) + divider + s
		} else if !d.detail {
			s = m.pluginPanelRow(d, i, now)
		}
		if show && b.Y == i+render.Variant(d.detail, d.detailTop, d.top) {
			start := b.X
			if d.detail && d.split() {
				start += g.previewLeft - g.optionLeft
			}
			s = ansi.Cut(s, 0, start) + b.HoverRow(ansi.Cut(s, start, start+b.Width), -1, th) + ansi.Cut(s, start+b.Width, ansi.StringWidth(s))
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
		g.editY = render.Variant(height >= 9, 2, height-2)
		rows[g.editY] = body(m.panelSearchRow(p, &g))
	}
	if pane {
		return rows, g
	}
	title := ansi.Truncate(p.title, bw-5, "…")
	return frame.Outline("popup", rows, bw, true, title, th), g
}

func (m *Model) pluginPanelRow(d *pluginPanel, i int, now time.Time) string {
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
	header := render.DisplayFoldHeaderAt(item, th, width, nil, "", now)
	if header.LiveSecond != 0 {
		m.lay.pluginTimer = true
	}
	label := ansi.Cut(render.At(header.Lines, 0), 2, width)
	if j == d.selected {
		return render.ActiveSessionRow(ansi.Strip(label), width, th)
	}
	return "  " + label
}

func (m *Model) panelSearchRow(p *popup, g *popupGeom) string {
	d, th := p.panel, m.opts.Theme
	count := fmt.Sprintf(" %d/%d", len(d.items()), len(d.searchable))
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
	pos := render.Variant(total > d.height, fmt.Sprintf(" %d/%d", top+d.height, total), "")
	cancel := m.keyLabel("tui.select.cancel")
	action := render.Variant(p.hasEdit || d.filtered != nil, cancel+m.tr(" clear", " 清除"), cancel+m.tr(" close", " 关闭"))
	search := render.Variant(!d.detail && !p.hasEdit && len(d.searchable) > 0, m.tr("/ search · ", "/ 搜索 · "), "")
	groups := render.Variant(len(d.tabs) > 1, m.tr("←→/tab group · ", "←→/tab 分组 · "), "")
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
	short := render.Variant(p.hasEdit || !d.detail && len(d.items()) > 0, m.popupConfirmKey()+" · "+cancel, cancel)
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

// A view only exposes local controls. Opaque card actions are never
// accepted from a command response, even if a daemon sends them.
func localControls(page render.DisplayPage) ([]string, []render.PluginButton) {
	return page.Lines, slices.DeleteFunc(page.Buttons, func(b render.PluginButton) bool { return !b.Local() })
}

func (d *pluginPanel) currentControl() (render.PluginButton, bool) {
	controls, top := d.controls, d.top
	if d.detail {
		controls, top = d.detailControls, d.detailTop
	} else if len(d.items()) != 0 || d.filtered != nil {
		return render.PluginButton{}, false
	}
	if len(controls) == 0 || d.focus < 0 {
		return render.PluginButton{}, false
	}
	d.focus = min(d.focus, len(controls)-1)
	for d.focus > 0 && controls[d.focus].Y >= top+d.height {
		d.focus--
	}
	for d.focus+1 < len(controls) && controls[d.focus].Y < top {
		d.focus++
	}
	b := controls[d.focus]
	return b, b.Y >= top && b.Y < top+d.height
}

func (d *pluginPanel) moveControl(delta int) bool {
	if delta != 1 && delta != -1 {
		return false
	}
	if _, ok := d.currentControl(); !ok {
		return false
	}
	controls, top := d.controls, d.top
	if d.detail {
		controls, top = d.detailControls, d.detailTop
	}
	i := d.focus + delta
	if i < 0 || i >= len(controls) || controls[i].Y < top || controls[i].Y >= top+d.height {
		return false
	}
	d.focus = i
	return true
}

func (d *pluginPanel) activateControl() bool {
	b, ok := d.currentControl()
	if ok {
		d.activate(b)
	}
	return ok
}

// Remember only the top-level sections keyed by plugin ID. Nested
// controls can have response-local paths and stay owned by the panel.
func (d *pluginPanel) bindSummaryFolds(folds map[string]bool) {
	d.summaryFolds = folds
	if d.state.Folds == nil {
		d.state.Folds = make(map[string]bool)
	}
	for _, section := range d.summary {
		path := d.path + "/" + strconv.Quote(section.Key)
		if _, ok := folds[path]; !ok {
			folds[path] = true
		}
		d.state.Folds[path] = folds[path]
	}
}

func (d *pluginPanel) activate(b render.PluginButton) {
	d.state.Activate(b)
	if _, ok := d.summaryFolds[b.Path]; ok && b.Fold {
		d.summaryFolds[b.Path] = d.state.Folds[b.Path]
	}
	d.blocks, d.preview, d.controls, d.detailControls = nil, nil, nil, nil
}

func (d *pluginPanel) controlAt(g popupGeom, x, y int) (render.PluginButton, int, bool) {
	if y >= g.optionY && y < g.optionY+g.rows {
		controls, left, top := d.controls, g.optionLeft, d.top
		if d.detail && !d.split() || d.split() && x >= g.previewLeft {
			controls, top = d.detailControls, d.detailTop
			if d.split() {
				left = g.previewLeft
			}
		} else if d.filtered != nil {
			return render.PluginButton{}, 0, false
		}
		for i, b := range controls {
			if b.Contains(x-left, top+y-g.optionY) {
				return b, i, true
			}
		}
	}
	return render.PluginButton{}, 0, false
}
