package tui

import (
	"fmt"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/toolviews"
	"github.com/yaocccc/mogu/internal/view"
)

// The tool inspector is ported from pi-goui internal/core/ui/tool_inspector.go:
// hovering near the top right of an expanded tool card reveals " 查看 ↗ ";
// clicking it shows the unabridged result in a pane right of the transcript
// (full screen below 60 columns). A Worker batch is inspected per task: a
// task row (the button or the whole row) opens the task's own conversation,
// read-only and live (worker_page.go); tool cards in it open nested pages
// with "← Back". Without a readable recording it falls back to a brief page
// built from the batch's details. Not ported: text selection, resizing.

// toolInspectButton is the hover button; hit tests measure this label.
func (m *Model) toolInspectButton() string { return m.tr(" View ↗ ", " 查看 ↗ ") }

// inspectorCloseButton closes the pane; hit tests measure this label.
func (m *Model) inspectorCloseButton() string { return m.tr(" Close ×", " 关闭 ×") }

// inspectorBackLabel leads a nested page's title; hit tests measure it.
func (m *Model) inspectorBackLabel() string { return m.tr("← Back", "← 返回") }

// toolInspector belongs to one tab and one tool (or Worker task), not to a
// list position.
type toolInspector struct {
	tabID       int
	itemID      string
	task        string // a Worker task key; empty inspects the whole tool
	sourceIndex int
	offset      int
	cache       inspectorKey
	rows        render.DocumentRows
	title       string
	// parent is the page a nested inspector returns to; worker reads a
	// Worker task's recording (nil for a plain tool).
	parent *toolInspector
	worker *workerPage
}

type inspectorKey struct {
	name, text, args, details, task, reason string
	running, failed, result                 bool
	images, width                           int
	theme                                   config.Theme
	tools                                   *render.ToolViews
}

// toolIndex resolves a tool item by ID; cached positions are hints only and
// are rebuilt after a history reload.
func (t *tab) toolIndex(id string) (int, bool) {
	items := t.snapshot.Items
	if i, ok := t.inspectIDs[id]; ok && i < len(items) && summaryID(items[i].ID, t.snapshot.ItemBase+i) == id {
		return i, render.IsTool(items[i].Role)
	}
	t.inspectIDs = make(map[string]int)
	for i := range items {
		if render.IsTool(items[i].Role) {
			t.inspectIDs[summaryID(items[i].ID, t.snapshot.ItemBase+i)] = i
		}
	}
	i, ok := t.inspectIDs[id]
	return i, ok
}

// inspectedTool is the inspected item, or a Worker task resolved as an item
// with its title. It is false once the tab changed or the item is gone.
func (m *Model) inspectedTool() (view.Item, string, bool) { return m.inspectorItem(&m.inspector) }

// inspectorItem resolves p's item: from the tab's transcript, or for a
// nested page from its parent's recording.
func (m *Model) inspectorItem(p *toolInspector) (view.Item, string, bool) {
	t := m.cur
	if t == nil || p.itemID == "" || t.id != p.tabID {
		return view.Item{}, "", false
	}
	var it view.Item
	if p.parent != nil {
		w := p.parent.worker
		if !w.conversation() {
			return view.Item{}, "", false
		}
		var ok bool
		if it, ok = w.item(p.itemID); !ok {
			return view.Item{}, "", false
		}
	} else {
		items := t.snapshot.Items
		i := p.sourceIndex
		if i >= len(items) || items[i].ID != p.itemID {
			var ok bool
			if i, ok = t.toolIndex(p.itemID); !ok {
				return view.Item{}, "", false
			}
			p.sourceIndex = i
		}
		it = items[i]
	}
	if !render.IsTool(it.Role) {
		return view.Item{}, "", false
	}
	if p.task == "" || it.ToolSummary {
		return it, "", true
	}
	return toolviews.WorkerTask(it, p.task)
}

func (m *Model) inspectorOpen() bool { _, _, ok := m.inspectedTool(); return ok }

// inspectorFullscreen: below 60 columns the details replace the main pane.
func (m *Model) inspectorFullscreen() bool { return m.width < 60 && m.inspectorOpen() }

// detailWidth is pi-goui's split detail pane: min(60, w/3), or the width it
// was dragged to (panel_resize.go), leaving the transcript at least 40
// columns.
func (m *Model) detailWidth(w, side int) int {
	if w < 60 || !m.inspectorOpen() {
		return 0
	}
	return max(0, min(m.detailPreferred(w), w-side-minMain))
}

// inspectorBounds is the pane in screen columns, from the last frame.
func (m *Model) inspectorBounds() (x, width int) { return m.lay.detailX, m.lay.detailW }

func (m *Model) inspectorContains(x, y int) bool {
	left, width := m.inspectorBounds()
	return width > 0 && m.inspectorOpen() && x >= left && x < left+width && y >= 0 && y < m.height
}

// inspectorContentBounds excludes the divider and horizontal padding.
// Fullscreen details replace the transcript, so there is no divider.
func (m *Model) inspectorContentBounds() (x, width int) {
	left, width := m.inspectorBounds()
	if m.width < 60 {
		pad := min(1, max(0, (width-1)/2))
		return left + pad, width - 2*pad
	}
	start, inner := render.SidebarContentBounds(width, false)
	return left + start, inner
}

func (m *Model) inspectorBodyTop() int {
	w := m.inspector.worker
	if w.conversation() && w.contractPreview != "" {
		return 2 // title and contract control
	}
	return 1
}

func (m *Model) inspectorBodyHeight() int { return max(0, m.height-m.inspectorBodyTop()-1) }

func (m *Model) inspectorContractTarget(x, y int) bool {
	if y != 1 || m.inspectorBodyTop() != 2 || y >= m.height-1 {
		return false
	}
	left, width := m.inspectorContentBounds()
	return x >= left && x < left+width
}

// openInspector shows block's details: the tool, or one Worker task, whose
// recording it starts reading.
func (m *Model) openInspector(t *tab, b render.Block) tea.Cmd {
	m.inspector = toolInspector{tabID: t.id, itemID: b.ID}
	if b.InspectorTask != "" {
		m.inspector.itemID, m.inspector.task = b.InspectorParent, b.InspectorTask
		if idx, ok := t.toolIndex(b.InspectorParent); ok {
			m.inspector.worker = m.newWorkerPage(t, t.snapshot.Items[idx], b.InspectorTask)
		}
	}
	m.dismissFooter(t)
	m.side.tooltip = nil
	t.dirty = true // the transcript reflows to the narrower pane
	if cmd := m.loadToolDetails(t, m.inspector.itemID); cmd != nil {
		return cmd
	}
	return m.requestWorker(m.inspector.worker)
}

// openNested shows a block of the open recording on a page that returns
// to it. Recordings of Worker tasks inside a recording are not served.
func (m *Model) openNested(b render.Block) {
	old := m.inspector
	next := toolInspector{tabID: old.tabID, itemID: b.ID, parent: &old}
	if b.InspectorTask != "" {
		next.itemID, next.task = b.InspectorParent, b.InspectorTask
		m.workerGen++
		next.worker = &workerPage{gen: m.workerGen, fallback: workerNested}
	}
	m.inspector = next
}

func (m *Model) closeInspector() {
	m.inspector = toolInspector{}
	if t := m.cur; t != nil {
		t.dirty = true
	}
}

// backInspector returns from a nested page, or closes the pane.
func (m *Model) backInspector() {
	if m.inspector.parent == nil {
		m.closeInspector()
		return
	}
	m.inspector = *m.inspector.parent
}

// syncInspector closes an inspector whose tab is no longer focused or whose
// item disappeared, so returning to the tab does not reopen it.
func (m *Model) syncInspector() {
	if m.inspector.itemID != "" && !m.inspectorOpen() {
		m.closeInspector()
	}
}

// inspectorRows lays out the details for the pane's body width, cached by
// the item's content, width and theme; a streaming update rebuilds them.
func (m *Model) inspectorRows() render.DocumentRows {
	item, title, ok := m.inspectedTool()
	if !ok {
		return render.DocumentRows{}
	}
	_, bodyWidth := m.inspectorContentBounds()
	p := &m.inspector
	if m.freezing(selPane, m.cur.id) {
		return p.rows // the held selection's snapshot (selection.go)
	}
	if m.resizing() && inspectorRowCount(p.rows) > 0 && p.title != "" {
		return p.rows // clipped until the divider is let go
	}
	defer func() { m.adoptRows(selPane, p.rows) }()
	if w := p.worker; w.conversation() {
		p.cache, p.title = inspectorKey{}, title
		p.rows = m.workerRows(w, bodyWidth)
		bottom := max(0, inspectorRowCount(p.rows)-m.inspectorBodyHeight())
		if w.follow {
			p.offset = bottom
		}
		p.offset = min(max(0, p.offset), bottom)
		return p.rows
	}
	if item.ToolSummary {
		p.cache, p.title, p.offset = inspectorKey{}, item.ToolName, 0
		status := m.tr("Loading…", "加载中…")
		if m.cur.historyFailed[historyTarget{m.cur.snapshot.ItemBase + p.sourceIndex, item.ID}] {
			status = m.tr("Load failed · click to retry", "加载失败 · 点击重试")
		}
		p.rows = render.PlainRows([]string{clip(status, bodyWidth)})
		return p.rows
	}
	reason := ""
	if p.worker != nil {
		reason = m.workerReasonText(p.worker.fallback)
	}
	key := p.cache
	// Compare in place before building a new key: converting the payloads on
	// every motion or wheel event would copy a large task snapshot each time.
	if key.name != item.ToolName || key.text != item.Text || key.args != string(item.Arguments) ||
		key.details != string(item.Details) || key.task != p.task || key.reason != reason || key.running != item.Running ||
		key.failed != item.Error || key.result != item.HasResult || key.images != len(item.Images) ||
		key.width != bodyWidth || key.theme != m.opts.Theme || key.tools != m.tools {
		p.cache = inspectorKey{item.ToolName, item.Text, string(item.Arguments), string(item.Details), p.task, reason,
			item.Running, item.Error, item.HasResult, len(item.Images), bodyWidth, m.opts.Theme, m.tools}
		if p.task != "" {
			p.rows = render.PlainRows(toolviews.WorkerTaskSummary(item, reason, m.opts.Theme, bodyWidth))
			p.title = title
		} else {
			p.rows = render.PlainRows(render.ToolResultRows(item, m.opts.Theme, bodyWidth, m.tools))
			p.title = render.ToolResultTitle(item)
		}
	}
	p.offset = min(max(0, p.offset), max(0, inspectorRowCount(p.rows)-m.inspectorBodyHeight()))
	return p.rows
}

// inspectorRowCount: an absent page has no rows.
func inspectorRowCount(rows render.DocumentRows) int {
	if rows == (render.DocumentRows{}) {
		return 0
	}
	return rows.LineCount()
}

// inspectorView lays out the title, optional contract, scrollable body and footer.
func (m *Model) inspectorView() []string {
	left, width := m.inspectorContentBounds()
	h := m.height
	rows := m.inspectorRows()
	count := inspectorRowCount(rows)
	th := m.opts.Theme
	title := m.inspector.title
	w := m.inspector.worker
	switch {
	case w.conversation():
		title = m.tr("Read-only · ", "只读 · ") + title
	case w != nil:
		title = m.tr("Brief details · ", "简要详情 · ") + title
	}
	if m.inspector.parent != nil {
		title = m.inspectorBackLabel() + " · " + title
	}
	title = line(title)
	if rect, ok := m.inspectorCloseRect(); ok {
		title = fit(title, rect.x-left) + paint(m.inspectorCloseButton(), m.inspectorButtonColor(rect))
	}
	out := []string{title}
	top := m.inspectorBodyTop()
	var contractStart, contractEnd int
	if top == 2 {
		label := render.Variant(w.contractOpen, "⌄ ", "› ") + m.tr("Task contract", "任务契约")
		row := paint(label, th.Accent)
		if !w.contractOpen {
			row += paint("  "+w.contractPreview, th.Muted)
		}
		out = append(out, render.SidebarHoverRow(clip(row, width), width, th))
		// workerInputItems puts the expanded contract before the conversation.
		if w.contractOpen && len(w.doc.Blocks) > 0 && w.doc.Blocks[0].Role == render.MarkdownRole {
			b := w.doc.Blocks[0]
			contractStart, contractEnd = w.head+b.Start, w.head+b.End
		}
	}
	var activity map[int]bool
	if w.conversation() && w.busy {
		activity = make(map[int]bool, len(w.doc.ActivityRows))
		for _, r := range w.doc.ActivityRows {
			activity[r+w.head] = true
		}
	}
	var button hitRect
	showButton := false
	if m.side.pointerKnown {
		_, button, showButton = m.paneInspectBlock(m.side.pointerX, m.side.pointerY)
	}
	copyRow, copyAt := -1, render.MessageAction{}
	if m.side.pointerKnown {
		if col, r, ok := m.paneDocCell(m.side.pointerX, m.side.pointerY); ok {
			if a, ok := w.doc.MessageTargetAt(r, col); ok && a.CopyOnly {
				copyRow, copyAt = r+w.head, a
			}
		}
	}
	for i := 0; i < m.inspectorBodyHeight(); i++ {
		line := ""
		if row := m.inspector.offset + i; row < count {
			line = rows.Line(row)
			if activity[row] {
				line = render.AnimateToolActivity(line, th, m.frame)
			}
			line = m.docHighlight(selPane, rows, row, line)
			if row == copyRow {
				line = render.HoverCopy(line, copyAt.Start, copyAt.End, th)
			}
			if row >= contractStart && row < contractEnd {
				line = render.SidebarHoverRow(line, width, th)
			}
			if showButton && button.y == i+top {
				x := button.x - left
				line = backdrop(line, 0, x) + paint(m.toolInspectButton(), m.inspectorButtonColor(button)) + backdrop(line, x+button.w, max(x+button.w, ansi.StringWidth(line)))
			}
		}
		out = append(out, line)
	}
	if h > top {
		status := fmt.Sprintf(m.tr("%d–%d / %d · wheel · Esc", "%d–%d / %d · 滚轮 · Esc"), min(count, m.inspector.offset+1), min(count, m.inspector.offset+m.inspectorBodyHeight()), count)
		out = append(out, paint(status, th.Muted))
	}
	out = fitRows(out, width, h)
	pad := strings.Repeat(" ", min(1, max(0, (m.lay.detailW-width)/2)))
	for i := range out {
		out[i] = pad + out[i] + pad
	}
	if !m.inspectorFullscreen() {
		render.SidebarDivider(out, false, th)
	}
	return out
}

// inspectorButtonColor brightens a button while the pointer is on it.
func (m *Model) inspectorButtonColor(r hitRect) string {
	hover := m.side.pointerKnown && r.contains(m.side.pointerX, m.side.pointerY)
	return render.Variant(hover, m.opts.Theme.Text, m.opts.Theme.Muted)
}

// inspectorCloseRect is the close button in screen coordinates.
func (m *Model) inspectorCloseRect() (hitRect, bool) {
	left, width := m.inspectorContentBounds()
	w := ansi.StringWidth(m.inspectorCloseButton())
	if width < w || m.height < 1 {
		return hitRect{}, false
	}
	return hitRect{x: left + width - w, y: 0, w: w}, true
}

func (m *Model) inspectorCloseTarget(x, y int) bool {
	if !m.inspectorContains(x, y) || !m.pointerInteractive() {
		return false
	}
	rect, ok := m.inspectorCloseRect()
	return ok && rect.contains(x, y)
}

// inspectorBackTarget is the "← Back" label of a nested page's title.
func (m *Model) inspectorBackTarget(x, y int) bool {
	if m.inspector.parent == nil || !m.inspectorContains(x, y) || !m.pointerInteractive() || y != 0 {
		return false
	}
	start, _ := m.inspectorContentBounds()
	return x >= start && x < start+ansi.StringWidth(m.inspectorBackLabel())
}

// paneDocCell maps a screen cell in the pane's body to a document cell of
// the open recording (column, row); false outside the document.
func (m *Model) paneDocCell(x, y int) (col, row int, ok bool) {
	w := m.inspector.worker
	top := m.inspectorBodyTop()
	if !w.conversation() || !w.loaded || !m.inspectorContains(x, y) || y < top || y >= top+m.inspectorBodyHeight() {
		return 0, 0, false
	}
	left, width := m.inspectorContentBounds()
	if x < left || x >= left+width {
		return 0, 0, false
	}
	row = m.inspector.offset + y - top - w.head
	if row < 0 || row >= w.doc.LineCount() {
		return 0, 0, false
	}
	return x - left, row, true
}

// paneSurface is the open recording as an inspect surface.
func (m *Model) paneSurface() inspectSurface {
	w := m.inspector.worker
	return inspectSurface{
		doc: &w.doc, top: max(0, m.inspector.offset-w.head), height: m.inspectorBodyHeight(),
		tool: func(id string) (bool, bool) {
			it, ok := w.item(id)
			return ok && render.IsTool(it.Role), toolviews.InspectableCollection(it)
		},
		frame: &w.frame, bottom: &w.bottom, width: w.docWidth, theme: w.docTheme,
	}
}

// paneInspectBlock is pi-goui's conversationInspectTarget: the " View ↗ "
// button of a tool card in the open recording, in screen coordinates.
func (m *Model) paneInspectBlock(x, y int) (render.Block, hitRect, bool) {
	col, row, ok := m.paneDocCell(x, y)
	if !ok || m.sel.dragging || !m.pointerInteractive() || m.top() != nil {
		return render.Block{}, hitRect{}, false
	}
	w := m.inspector.worker
	b, rect, ok := m.paneSurface().at(col, row, ansi.StringWidth(m.toolInspectButton()))
	if !ok {
		return render.Block{}, hitRect{}, false
	}
	left, _ := m.inspectorContentBounds()
	rect.x += left
	top := m.inspectorBodyTop()
	rect.y += w.head + top - m.inspector.offset
	if rect.y < top || rect.y >= top+m.inspectorBodyHeight() {
		return render.Block{}, hitRect{}, false
	}
	return b, rect, true
}

// paneInputTarget is a list toggle ("Show N more") of a user message in
// the open recording.
func (m *Model) paneInputTarget(x, y int) (string, bool) {
	col, row, ok := m.paneDocCell(x, y)
	if !ok || !m.pointerInteractive() || m.top() != nil {
		return "", false
	}
	return m.inspector.worker.inputAction(col, row)
}

// paneTarget reports what a click at (x, y) in the open recording does:
// open a tool or task page, or fold a block.
func (m *Model) paneTarget(x, y int) (b render.Block, open, fold bool) {
	if b, rect, ok := m.paneInspectBlock(x, y); ok && rect.contains(x, y) {
		return b, true, false
	}
	_, row, ok := m.paneDocCell(x, y)
	if !ok {
		return render.Block{}, false, false
	}
	w := m.inspector.worker
	if b, ok := taskRowBlock(w.doc.Blocks, row); ok {
		return b, true, false
	}
	b, fold = foldBlockAt(w.doc.Blocks, row)
	return b, false, fold
}

// inspectorClick handles a click inside the pane; it reports whether the
// click belonged to the pane.
func (m *Model) inspectorClick(v tea.Mouse) (tea.Cmd, bool) {
	if m.top() != nil || !m.inspectorContains(v.X, v.Y) {
		return nil, false
	}
	m.sideFocus = false
	switch {
	case m.inspectorCloseTarget(v.X, v.Y):
		m.closeInspector()
	case m.inspectorBackTarget(v.X, v.Y):
		m.backInspector()
	case m.inspectorContractTarget(v.X, v.Y):
		w := m.inspector.worker
		w.contractOpen = !w.contractOpen
		w.dirty = true
		if w.contractOpen {
			w.savedOffset, w.savedFollow = m.inspector.offset, w.follow
			m.inspector.offset, w.follow = 0, false
		} else {
			m.inspector.offset, w.follow = w.savedOffset, w.savedFollow
		}
	default:
		if b, rect, ok := m.paneInspectBlock(v.X, v.Y); ok && rect.contains(v.X, v.Y) {
			m.openNested(b) // a button acts at once
			break
		}
		// Text starts a selection; an unmoved press acts on release.
		if !m.beginSelection(v, selPane) {
			return m.paneTap(v.X, v.Y, false), true
		}
	}
	return nil, true
}

// paneTap is a click in the pane's body: a list toggle, a task row, a file
// or link (released only) or a fold of the open recording.
func (m *Model) paneTap(x, y int, released bool) tea.Cmd {
	if !m.inspectorContains(x, y) {
		return nil
	}
	if item, _, ok := m.inspectedTool(); ok && item.ToolSummary {
		return m.loadToolDetails(m.cur, m.inspector.itemID)
	}
	if key, ok := m.paneInputTarget(x, y); ok {
		m.inspector.worker.toggleInput(key)
		return nil
	}
	b, open, fold := m.paneTarget(x, y)
	if open {
		m.openNested(b)
		return nil
	}
	if raw, ok := m.paneTargetAt(x, y); ok && released {
		return m.clickTarget(raw, m.current().cwd)
	}
	if fold {
		// Fold the block at this document row (pi-goui ToggleFold).
		w := m.inspector.worker
		w.folds[b.ID], w.dirty = !b.Expanded, true
	}
	return nil
}

// inspectorWheel scrolls the pane by three rows. Scrolling up a live
// recording stops following its end; reaching the end follows again.
func (m *Model) inspectorWheel(x, y, delta int) bool {
	if m.top() != nil || !m.inspectorContains(x, y) {
		return false
	}
	rows := m.inspectorRows()
	bottom := max(0, inspectorRowCount(rows)-m.inspectorBodyHeight())
	m.inspector.offset = min(max(0, m.inspector.offset+delta), bottom)
	if w := m.inspector.worker; w.conversation() {
		w.follow = delta > 0 && m.inspector.offset >= bottom
	}
	return true
}

// inspectorPointer: the pane's targets show a hand.
func (m *Model) inspectorPointer(x, y int) bool {
	if m.inspectorCloseTarget(x, y) || m.inspectorBackTarget(x, y) || m.inspectorContractTarget(x, y) {
		return true
	}
	if _, ok := m.paneInputTarget(x, y); ok {
		return true
	}
	if _, ok := m.paneTargetAt(x, y); ok {
		return true
	}
	_, open, fold := m.paneTarget(x, y)
	return open || fold
}

// inspectorKey routes the view toggles to an open recording while it has
// the pointer or the whole screen; the main transcript keeps its state.
func (m *Model) inspectorToggle(match func(string) bool) bool {
	w := m.inspector.worker
	if !w.conversation() || !m.inspectorOpen() {
		return false
	}
	if !m.inspectorFullscreen() && !(m.side.pointerKnown && m.inspectorContains(m.side.pointerX, m.side.pointerY)) {
		return false
	}
	switch {
	case match("app.thinking.toggle"):
		w.toggleThinking()
	case match("mogu.tools.toggle"):
		w.toggleTools()
	default:
		return false
	}
	return true
}

func blockAtOrBefore(blocks []render.Block, row int) int {
	return sort.Search(len(blocks), func(i int) bool { return blocks[i].Start > row }) - 1
}

// inspectSurface is a rendered transcript the inspect button can appear
// on: the main transcript or an open recording. Rows are document rows.
type inspectSurface struct {
	doc         *render.Document
	top, height int // visible document rows
	// tool reports whether id is a tool item and a collection (Worker batch).
	tool   func(id string) (exists, collection bool)
	frame  **render.Block
	bottom *int
	// width and theme of the layout locate borderless (style2/style3) cards.
	width int
	theme config.Theme
}

// at returns the block whose button is revealed near document cell (col,
// row) and the button in document coordinates. Blocks are published in row
// order with Worker tasks right after their tool; only the block at this
// row (or its enclosing tool) can show a button, inside the result frame.
func (s inspectSurface) at(col, row, buttonW int) (render.Block, hitRect, bool) {
	blocks := s.doc.Blocks
	i := blockAtOrBefore(blocks, row)
	if i < 0 || row >= blocks[i].End {
		return render.Block{}, hitRect{}, false
	}
	action, b := blocks[i], blocks[i]
	buttonRow := b.Start + 2
	if b.InspectorTask != "" {
		parent := b.InspectorParent
		i = sort.Search(i+1, func(i int) bool { return blocks[i].ID == parent || blocks[i].InspectorParent == parent })
		if i >= len(blocks) || blocks[i].ID != parent {
			return render.Block{}, hitRect{}, false
		}
		b, buttonRow = blocks[i], action.Start
	}
	left, right, minimal := render.MessageColumns(s.width, s.theme)
	gutter := !minimal && render.ToolResultGutter(s.theme)
	top := b.Start + 1
	if (minimal || gutter) && action.InspectorTask == "" {
		// Unboxed results start right under the call row.
		buttonRow = top
	}
	if minimal || gutter {
		top = b.Start
	}
	if !b.Expanded || !render.IsTool(b.Role) || buttonRow <= top || row < top ||
		row < buttonRow-1 || row > buttonRow+1 || buttonRow < s.top || buttonRow >= s.top+s.height {
		return render.Block{}, hitRect{}, false
	}
	exists, collection := s.tool(b.ID)
	if !exists || action.InspectorTask == "" && collection || top < 0 || max(row, buttonRow) >= min(b.End, s.doc.LineCount()) {
		return render.Block{}, hitRect{}, false
	}
	switch {
	case gutter:
		// Padded inside the framed assistant message ("│ … │").
		left, right = 0, ansi.StringWidth(s.doc.Line(buttonRow))-3
	case minimal:
		right--
	default:
		line := ansi.Strip(s.doc.Line(top))
		lb, rb := strings.IndexAny(line, "╭┌"), strings.LastIndexAny(line, "╮┐")
		if lb < 0 || rb < lb {
			return render.Block{}, hitRect{}, false
		}
		left, right = ansi.StringWidth(line[:lb]), ansi.StringWidth(line[:rb])
	}
	rect := hitRect{x: right - buttonW, y: buttonRow, w: buttonW}
	if right-left < max(10, buttonW+1) || col < left || col > right || !nearButton(rect.x, rect.y, rect.w, col, row) {
		return render.Block{}, hitRect{}, false
	}
	if minimal || gutter {
		return action, rect, true
	}
	// Cache the enclosing result frame: moving across the tasks of a large
	// Worker card must not parse the card's borders again and again.
	key := &blocks[i]
	if *s.frame != key {
		*s.frame, *s.bottom = key, top
		for j := top + 1; j < min(b.End, s.doc.LineCount()); j++ {
			corner := ansi.Cut(ansi.Strip(s.doc.Line(j)), left, left+1)
			if corner == "╰" || corner == "└" {
				*s.bottom = j
				break
			}
		}
	}
	if row > *s.bottom || buttonRow >= *s.bottom {
		return render.Block{}, hitRect{}, false
	}
	return action, rect, true
}

// taskRowBlock is the Worker task row at document row: the whole row opens
// the task like its button, while the batch card is expanded.
func taskRowBlock(blocks []render.Block, row int) (render.Block, bool) {
	i := blockAtOrBefore(blocks, row)
	if i < 0 || row >= blocks[i].End || blocks[i].InspectorTask == "" {
		return render.Block{}, false
	}
	b := blocks[i]
	for j := i - 1; j >= 0; j-- {
		if blocks[j].ID == b.InspectorParent {
			return b, blocks[j].Expanded
		}
	}
	return render.Block{}, false
}

// toolInspectBlock returns the block whose button is revealed near screen
// cell (x, y) of the main transcript and the button in screen coordinates.
func (m *Model) toolInspectBlock(x, y int) (render.Block, hitRect, bool) {
	t, l := m.cur, m.lay
	mx, row, ok := m.transcriptCell(x, y, true)
	if !ok || m.sel.dragging || m.height < 8 {
		return render.Block{}, hitRect{}, false
	}
	surface := inspectSurface{doc: &t.doc, top: t.offset, height: l.bodyHeight, frame: &t.inspectFrame, bottom: &t.inspectBottom,
		width: t.docWidth, theme: m.opts.Theme,
		tool: func(id string) (bool, bool) {
			idx, ok := t.toolIndex(id)
			return ok, ok && toolviews.InspectableCollection(t.snapshot.Items[idx])
		}}
	b, rect, ok := surface.at(mx, row, ansi.StringWidth(m.toolInspectButton()))
	if !ok {
		return render.Block{}, hitRect{}, false
	}
	rect.x += l.mainX
	rect.y += l.bodyTop - t.offset
	return b, rect, true
}

// taskRowAt is the Worker task row under screen cell (x, y) of the main
// transcript.
func (m *Model) taskRowAt(x, y int) (render.Block, bool) {
	_, row, ok := m.transcriptCell(x, y, true)
	if !ok {
		return render.Block{}, false
	}
	return taskRowBlock(m.cur.doc.Blocks, row)
}

func (m *Model) overlayToolInspect(rows []string) {
	if !m.side.pointerKnown {
		return
	}
	if _, rect, ok := m.toolInspectBlock(m.side.pointerX, m.side.pointerY); ok {
		m.overlayButton(rows, rect, m.toolInspectButton(), false)
	}
}

// Button coordinates are screen cells, while rows start at the main body's top.
func (m *Model) overlayButton(rows []string, rect hitRect, text string, keepBackground bool) {
	i, x := rect.y-m.lay.bodyTop, rect.x-m.lay.mainX
	if i < 0 || i >= len(rows) {
		return
	}
	row := rows[i]
	label := paint(text, m.inspectorButtonColor(rect))
	if keepBackground {
		// A fork button can cover painted padding in a bubble title row.
		gap, cells := strings.Repeat(" ", rect.w), ansi.Cut(row, x, x+rect.w)
		if ansi.Strip(cells) == gap && strings.Contains(cells, gap) {
			label = strings.Replace(cells, gap, label, 1)
		}
	}
	rows[i] = backdrop(row, 0, x) + label + backdrop(row, x+rect.w, max(x+rect.w, ansi.StringWidth(row)))
}

// inspectorBlocksKey reports whether k may operate the transcript editor
// behind a full-screen inspector (pi-goui gates the same editing actions).
func (m *Model) inspectorBlocksKey(k tea.KeyPressMsg, ch string, match func(string) bool) bool {
	if !m.inspectorFullscreen() {
		return false
	}
	return k.Text != "" || match("app.clear") || match("app.editor.external") || match("app.clipboard.pasteImage") ||
		match("app.message.followUp") || match("tui.input.submit") || match("tui.input.tab") || m.opts.Keys.EditorAction(ch, true) != ""
}
