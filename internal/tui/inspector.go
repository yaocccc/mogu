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
// (full screen below 60 columns). A Worker batch is inspected per task: its
// task rows carry the button and open a brief page built from the batch's
// details. Not ported: child-session transcripts, text selection, resizing.

// toolInspectButton is the hover button; hit tests measure this label.
func (m *Model) toolInspectButton() string { return m.tr(" View ↗ ", " 查看 ↗ ") }

// inspectorCloseButton closes the pane; hit tests measure this label.
func (m *Model) inspectorCloseButton() string { return m.tr(" Close ×", " 关闭 ×") }

// workerTaskReason explains why a task page shows no child transcript.
func (m *Model) workerTaskReason() string {
	return m.tr("child-session transcript not available yet", "子会话记录暂不可用")
}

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
}

type inspectorKey struct {
	name, text, args, details, task string
	running, failed, result         bool
	images, width                   int
	theme                           config.Theme
	tools                           *render.ToolViews
}

// toolIndex resolves a tool item by ID; cached positions are hints only and
// are rebuilt after a history reload.
func (t *tab) toolIndex(id string) (int, bool) {
	items := t.snapshot.Items
	if i, ok := t.inspectIDs[id]; ok && i < len(items) && items[i].ID == id {
		return i, items[i].Role == "tool" || items[i].Role == "toolResult"
	}
	t.inspectIDs = make(map[string]int)
	for i := range items {
		if items[i].Role == "tool" || items[i].Role == "toolResult" {
			t.inspectIDs[items[i].ID] = i
		}
	}
	i, ok := t.inspectIDs[id]
	return i, ok
}

// inspectedTool is the inspected item, or a Worker task resolved as an item
// with its title. It is false once the tab changed or the item is gone.
func (m *Model) inspectedTool() (view.Item, string, bool) {
	p := &m.inspector
	t := m.cur
	if t == nil || p.itemID == "" || t.id != p.tabID {
		return view.Item{}, "", false
	}
	items := t.snapshot.Items
	i := p.sourceIndex
	if i >= len(items) || items[i].ID != p.itemID {
		var ok bool
		if i, ok = t.toolIndex(p.itemID); !ok {
			return view.Item{}, "", false
		}
		p.sourceIndex = i
	}
	it := items[i]
	if it.Role != "tool" && it.Role != "toolResult" {
		return view.Item{}, "", false
	}
	if p.task == "" {
		return it, "", true
	}
	return toolviews.WorkerTask(it, p.task)
}

func (m *Model) inspectorOpen() bool { _, _, ok := m.inspectedTool(); return ok }

// inspectorFullscreen: below 60 columns the details replace the main pane.
func (m *Model) inspectorFullscreen() bool { return m.width < 60 && m.inspectorOpen() }

// detailWidth is pi-goui's split detail pane: min(60, w/3), leaving the
// transcript at least 40 columns.
func (m *Model) detailWidth(w, side int) int {
	if w < 60 || !m.inspectorOpen() {
		return 0
	}
	return max(0, min(60, w/3, w-side-40))
}

// inspectorBounds is the pane in screen columns, from the last frame.
func (m *Model) inspectorBounds() (x, width int) { return m.lay.detailX, m.lay.detailW }

func (m *Model) inspectorContains(x, y int) bool {
	left, width := m.inspectorBounds()
	return width > 0 && m.inspectorOpen() && x >= left && x < left+width && y >= 0 && y < m.height
}

func (m *Model) inspectorInset() int {
	if _, width := m.inspectorBounds(); width < 4 {
		return 1
	}
	return 2
}

func (m *Model) inspectorBodyHeight() int { return max(0, m.height-4) }

// openInspector shows block's details: the tool, or one Worker task.
func (m *Model) openInspector(t *tab, b render.Block) {
	m.inspector = toolInspector{tabID: t.id, itemID: b.ID}
	if b.InspectorTask != "" {
		m.inspector.itemID, m.inspector.task = b.InspectorParent, b.InspectorTask
	}
	m.dismissFooter(t)
	m.side.tooltip = nil
	t.dirty = true // the transcript reflows to the narrower pane
}

func (m *Model) closeInspector() {
	m.inspector = toolInspector{}
	if t := m.cur; t != nil {
		t.dirty = true
	}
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
	_, width := m.inspectorBounds()
	bodyWidth := max(1, width-2*m.inspectorInset())
	p := &m.inspector
	key := p.cache
	// Compare in place before building a new key: converting the payloads on
	// every motion or wheel event would copy a large task snapshot each time.
	if key.name != item.ToolName || key.text != item.Text || key.args != string(item.Arguments) ||
		key.details != string(item.Details) || key.task != p.task || key.running != item.Running ||
		key.failed != item.Error || key.result != item.HasResult || key.images != len(item.Images) ||
		key.width != bodyWidth || key.theme != m.opts.Theme || key.tools != m.tools {
		p.cache = inspectorKey{item.ToolName, item.Text, string(item.Arguments), string(item.Details), p.task,
			item.Running, item.Error, item.HasResult, len(item.Images), bodyWidth, m.opts.Theme, m.tools}
		if p.task != "" {
			p.rows = render.PlainRows(toolviews.WorkerTaskSummary(item, m.workerTaskReason(), m.opts.Theme, bodyWidth, m.tools))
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

// inspectorView renders the pane: a title row with the close button, the
// body and pi-goui's "a–b / n · wheel · Esc" status, framed like the sidebar.
func (m *Model) inspectorView() []string {
	left, width := m.inspectorBounds()
	h := m.height
	rows := m.inspectorRows()
	count := inspectorRowCount(rows)
	th := m.opts.Theme
	title := m.inspector.title
	if rect, ok := m.inspectorCloseRect(); ok {
		title = fit(title, rect.x-left-m.inspectorInset()) + paint(m.inspectorCloseButton(), m.inspectorButtonColor(rect))
	}
	out := []string{title}
	for i := 0; i < m.inspectorBodyHeight(); i++ {
		line := ""
		if row := m.inspector.offset + i; row < count {
			line = rows.Line(row)
		}
		out = append(out, line)
	}
	if h > 3 {
		status := fmt.Sprintf(m.tr("%d–%d / %d · wheel · Esc", "%d–%d / %d · 滚轮 · Esc"), min(count, m.inspector.offset+1), min(count, m.inspector.offset+m.inspectorBodyHeight()), count)
		out = append(out, paint(status, th.Muted))
	}
	if h < 3 {
		out = nil
	}
	return fitRows(render.ToolResultFrame(out, width, th), width, h)
}

// inspectorButtonColor brightens a button while the pointer is on it.
func (m *Model) inspectorButtonColor(r hitRect) string {
	if m.side.pointerKnown && r.contains(m.side.pointerX, m.side.pointerY) {
		return m.opts.Theme.Text
	}
	return m.opts.Theme.Muted
}

// nearInspectorButton reveals the button within two cells and one row of
// it; the click target stays the padded label itself.
func nearInspectorButton(r hitRect, x, y int) bool {
	return x >= r.x-2 && x < r.x+r.w+2 && y >= r.y-1 && y <= r.y+1
}

// inspectorCloseRect is the close button in screen coordinates.
func (m *Model) inspectorCloseRect() (hitRect, bool) {
	left, width := m.inspectorBounds()
	inset := m.inspectorInset()
	w := ansi.StringWidth(m.inspectorCloseButton())
	if width-2*inset < w || m.height < 3 {
		return hitRect{}, false
	}
	return hitRect{x: left + width - inset - w, y: 1, w: w}, true
}

func (m *Model) inspectorCloseTarget(x, y int) bool {
	if !m.inspectorContains(x, y) || !m.pointerInteractive() {
		return false
	}
	rect, ok := m.inspectorCloseRect()
	return ok && rect.contains(x, y)
}

// inspectorClick handles a click inside the pane; it reports whether the
// click belonged to the pane.
func (m *Model) inspectorClick(v tea.Mouse) bool {
	if m.top() != nil || !m.inspectorContains(v.X, v.Y) {
		return false
	}
	m.sideFocus = false
	if m.inspectorCloseTarget(v.X, v.Y) {
		m.closeInspector()
	}
	return true
}

// inspectorWheel scrolls the pane by three rows.
func (m *Model) inspectorWheel(x, y, delta int) bool {
	if m.top() != nil || !m.inspectorContains(x, y) {
		return false
	}
	rows := m.inspectorRows()
	bottom := max(0, inspectorRowCount(rows)-m.inspectorBodyHeight())
	m.inspector.offset = min(max(0, m.inspector.offset+delta), bottom)
	return true
}

func blockAtOrBefore(blocks []render.Block, row int) int {
	return sort.Search(len(blocks), func(i int) bool { return blocks[i].Start > row }) - 1
}

// toolInspectBlock returns the block whose button is revealed near screen
// cell (x, y) and the button in screen coordinates. Blocks are published in
// row order with Worker tasks right after their tool; only the block at this
// row (or its enclosing tool) can show a button, inside the result frame.
func (m *Model) toolInspectBlock(x, y int) (render.Block, hitRect, bool) {
	t, l := m.cur, m.lay
	if t == nil || !m.pointerInteractive() || m.height < 8 || m.lay.fullSide || m.inspectorFullscreen() || m.showDashboard(t) {
		return render.Block{}, hitRect{}, false
	}
	mx := x - l.mainX
	if mx < 0 || mx >= l.mainW || y < l.bodyTop || y >= l.bodyTop+l.bodyHeight {
		return render.Block{}, hitRect{}, false
	}
	if l.toast.contains(mx, y) || m.footerPointer(t, mx, y) {
		return render.Block{}, hitRect{}, false
	}
	row := t.offset + y - l.bodyTop
	blocks := t.doc.Blocks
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
	top := b.Start + 1
	if !b.Expanded || (b.Role != "tool" && b.Role != "toolResult") || buttonRow <= top || row < top ||
		row < buttonRow-1 || row > buttonRow+1 || buttonRow < t.offset || buttonRow >= t.offset+l.bodyHeight {
		return render.Block{}, hitRect{}, false
	}
	idx, ok := t.toolIndex(b.ID)
	if !ok || (action.InspectorTask == "" && toolviews.InspectableCollection(t.snapshot.Items[idx])) {
		return render.Block{}, hitRect{}, false
	}
	if top < 0 || max(row, buttonRow) >= min(b.End, t.doc.LineCount()) {
		return render.Block{}, hitRect{}, false
	}
	s := ansi.Strip(t.doc.Line(top))
	lb, rb := strings.IndexAny(s, "╭┌"), strings.LastIndexAny(s, "╮┐")
	if lb < 0 || rb < lb {
		return render.Block{}, hitRect{}, false
	}
	left, right := ansi.StringWidth(s[:lb]), ansi.StringWidth(s[:rb])
	w := ansi.StringWidth(m.toolInspectButton())
	rect := hitRect{x: l.mainX + right - w, y: buttonRow - t.offset + l.bodyTop, w: w}
	if right-left < 10 || mx < left || mx > right || right-left-1 < w || !nearInspectorButton(rect, x, y) {
		return render.Block{}, hitRect{}, false
	}
	// Cache the enclosing result frame: moving across the tasks of a large
	// Worker card must not parse the card's borders again and again.
	key := &blocks[i]
	if t.inspectFrame != key {
		t.inspectFrame, t.inspectBottom = key, top
		for j := top + 1; j < min(b.End, t.doc.LineCount()); j++ {
			corner := ansi.Cut(ansi.Strip(t.doc.Line(j)), left, left+1)
			if corner == "╰" || corner == "└" {
				t.inspectBottom = j
				break
			}
		}
	}
	if row > t.inspectBottom || buttonRow >= t.inspectBottom {
		return render.Block{}, hitRect{}, false
	}
	return action, rect, true
}

// toolInspectClick opens the details when the click is on a button.
func (m *Model) toolInspectClick(x, y int) bool {
	b, rect, ok := m.toolInspectBlock(x, y)
	if !ok || !rect.contains(x, y) {
		return false
	}
	m.openInspector(m.cur, b)
	return true
}

// overlayToolInspect draws the revealed button over the visible transcript
// rows (main-pane coordinates, starting at the body's first row).
func (m *Model) overlayToolInspect(rows []string) {
	if !m.side.pointerKnown {
		return
	}
	_, rect, ok := m.toolInspectBlock(m.side.pointerX, m.side.pointerY)
	if !ok {
		return
	}
	i := rect.y - m.lay.bodyTop
	if i < 0 || i >= len(rows) {
		return
	}
	x := rect.x - m.lay.mainX
	row := rows[i]
	rows[i] = backdrop(row, 0, x) + paint(m.toolInspectButton(), m.inspectorButtonColor(rect)) + backdrop(row, x+rect.w, max(x+rect.w, ansi.StringWidth(row)))
}

// inspectorBlocksKey reports whether k may operate the transcript editor
// behind a full-screen inspector (pi-goui gates the same editing actions).
func (m *Model) inspectorBlocksKey(k tea.KeyPressMsg, match func(string) bool) bool {
	if !m.inspectorFullscreen() {
		return false
	}
	editing := k.Text != "" || match("app.clear") || match("app.editor.external") || match("app.clipboard.pasteImage") ||
		match("app.message.followUp") || match("tui.input.submit") || match("tui.input.tab") || match("tui.input.newLine")
	for _, a := range m.opts.Keys.Actions() {
		editing = editing || (strings.HasPrefix(a, "tui.editor.") && match(a))
	}
	return editing
}
