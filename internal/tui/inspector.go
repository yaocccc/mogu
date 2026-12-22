package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Hovering near the top right of an expanded tool card reveals " 查看 ↗ ";
// clicking it shows the unabridged result in a pane right of the transcript
// (full screen below 60 columns). Declared rows open a read-only recording
// with its display intro. Nested inspectors keep a path back to the recording.

// toolInspectButton is the hover button; hit tests measure this label.
func (m *Model) toolInspectButton() string { return m.tr(" View ↗ ", " 查看 ↗ ") }

// inspectorCloseButton closes the pane; hit tests measure this label.
func (m *Model) inspectorCloseButton() string { return m.tr(" Close ×", " 关闭 ×") }

// inspectorBackLabel leads a nested page's title; hit tests measure it.
func (m *Model) inspectorBackLabel() string { return m.tr("← Back", "← 返回") }

// toolInspector belongs to one tab and one tool (or child session), not to a
// list position.
type toolInspector struct {
	plugin      *popup // shared plugin inspector; named owns any tool subscription
	tabID       int
	itemID      string
	task        string // empty inspects the whole tool
	named       *namedToolView
	folds       map[string]bool
	targets     []render.Block
	liveSecond  int64
	sourceIndex int
	offset      int
	cache       inspectorKey
	rows        render.DocumentRows
	title       string
	// parent is the page a nested inspector returns to; child reads a
	// child session's recording (nil for a plain tool).
	parent *toolInspector
	child  *childPage
}

// Only the native tool inspector needs the full parent payload.
func (p *toolInspector) needsDetails(item *view.Item) bool {
	return p.named == nil && p.child == nil && (item.ToolSummary || deferredCard(item))
}

type inspectorKey struct {
	name, text, args, details, task, reason string
	running, failed, result                 bool
	images, width                           int
	theme                                   config.Theme
	display                                 *view.ToolDisplay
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

// inspectedTool is the inspected item, or a child session resolved as an item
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
	if p.parent != nil && p.parent.child == nil {
		// A row opened from the detail page refers to that page's item,
		// whether the detail came from the main feed or a recording.
		var ok bool
		if it, _, ok = m.inspectorItem(p.parent); !ok {
			return view.Item{}, "", false
		}
	} else if p.parent != nil {
		w := p.parent.child
		if _, _, ok := m.inspectorItem(p.parent); !ok || !w.conversation() {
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
	if !render.IsTool(it.Role) || it.DeferredBytes > 0 && !deferredCard(&it) {
		return view.Item{}, "", false
	}
	if p.child == nil {
		return it, "", true
	}
	if it.ToolID != p.child.toolID {
		return view.Item{}, "", false
	}
	return it, p.parent.title, true
}

func (m *Model) inspectorOpen() bool {
	// A subscribed named pane has a real item. Resolve its cached position
	// like the native inspector, except while waiting for resubscription.
	if m.inspector.plugin != nil && (m.inspector.named == nil || m.inspector.named.reconnect) {
		return m.cur != nil && m.inspector.tabID == m.cur.id
	}
	_, _, ok := m.inspectedTool()
	return ok
}

// inspectorFullscreen: below 60 columns the details replace the main pane.
func (m *Model) inspectorFullscreen() bool { return m.width < 60 && m.inspectorOpen() }

// detailWidth limits the preferred pane width so the transcript keeps
// at least 40 columns.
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

func (m *Model) inspectorBodyTop() int { return 1 }

func (m *Model) inspectorBodyHeight() int {
	if w := m.inspector.child; w != nil && w.flat {
		return max(0, m.height-m.inspectorBodyTop())
	}
	return max(0, m.height-m.inspectorBodyTop()-1)
}

// The host's raw inspector is independent of named views.
func (m *Model) openInspector(t *tab, b render.Block) tea.Cmd {
	if b.InspectorTask != "" {
		return m.openNamedTool(t, b)
	}
	m.inspector = toolInspector{tabID: t.id, itemID: b.ID}
	m.dismissFooter(t)
	m.side.tooltip = nil
	t.dirty = true
	return m.loadInspectorDetails(t)
}

// openNested shows a block of the open recording on a page that returns
// to it. Recordings of child sessions inside a recording are not served.
func (m *Model) openNested(b render.Block) {
	old := m.inspector
	// A nested page does not reflow the main transcript. Schedule its first
	// timer check before View has resolved any detail/intro timers.
	next := toolInspector{tabID: old.tabID, itemID: b.ID, parent: &old, liveSecond: -1}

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
	if p := m.inspector.plugin; p != nil && p.panel.detail {
		p.panel.back()
		return
	}
	if m.inspector.parent == nil {
		m.closeInspector()
		return
	}
	m.inspector = *m.inspector.parent
}

// syncInspector closes an inspector whose tab is no longer focused or whose
// item disappeared, so returning to the tab does not reopen it.
func (m *Model) syncInspector() {
	if (m.inspector.itemID != "" || m.inspector.plugin != nil) && !m.inspectorOpen() {
		m.closeInspector()
	}
}

// inspectorRows lays out the details for the pane's body width, cached by
// the item's content, width and theme; a streaming update rebuilds them.
func (m *Model) inspectorRows() render.DocumentRows {
	if m.inspector.plugin != nil {
		return m.inspector.rows
	}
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
	if w := p.child; w != nil && (w.flat || w.conversation()) {
		p.cache, p.title = inspectorKey{}, title
		if w.flat {
			p.rows = m.childLogRows(w, bodyWidth)
			p.targets, p.liveSecond = nil, w.logSecond
		} else {
			p.rows = m.childRows(w, bodyWidth, p.folds)
			p.targets, p.liveSecond = w.intro.Targets, w.intro.LiveSecond
		}
		bottom := max(0, inspectorRowCount(p.rows)-m.inspectorBodyHeight())
		if w.follow && w.conversation() {
			p.offset = bottom
		}
		p.offset = min(max(0, p.offset), bottom)
		return p.rows
	}
	if p.needsDetails(&item) {
		p.cache, p.title, p.offset = inspectorKey{}, item.ToolName, 0
		p.targets, p.liveSecond = nil, 0
		target := historyTarget{m.cur.snapshot.ItemBase + p.sourceIndex, item.ID}
		status := m.tr("Loading…", "加载中…")
		if m.cur.historyFailed[target] {
			status = m.tr("Load failed · click to retry", "加载失败 · 点击重试")
		} else if d := m.cur.deferred; !item.ToolSummary && (d == nil || !d.card || d.historyTarget != target) {
			// A new projection replaced an already loaded detail. Don't
			// download the entire batch again on every progress update.
			status = m.tr("Click to load details", "点击加载详情")
		}
		p.rows = render.PlainRows([]string{clip(status, bodyWidth)})
		return p.rows
	}
	reason := ""
	if p.child != nil {
		reason = m.childReasonText(p.child.fallback)
	}
	key := p.cache
	// Compare in place before building a new key: converting the payloads on
	// every motion or wheel event would copy a large task snapshot each time.
	if key.name != item.ToolName || key.text != item.Text || key.args != string(item.Arguments) ||
		key.details != string(item.Details) || key.task != p.task || key.reason != reason || key.running != item.Running ||
		key.failed != item.Error || key.result != item.HasResult || key.images != len(item.Images) ||
		key.width != bodyWidth || key.theme != m.opts.Theme || key.display != item.Display ||
		p.liveSecond != 0 && p.liveSecond != time.Now().Unix() {
		p.cache = inspectorKey{item.ToolName, item.Text, string(item.Arguments), string(item.Details), p.task, reason,
			item.Running, item.Error, item.HasResult, len(item.Images), bodyWidth, m.opts.Theme, item.Display}
		p.targets, p.liveSecond = nil, 0
		if p.child != nil {
			page := render.DisplayIntro(p.child.introBlocks(), m.opts.Theme, bodyWidth, p.folds)
			page.Lines = append(page.Lines, render.StyledLines(reason, m.opts.Theme.Warning, bodyWidth)...)
			p.title = title
			p.rows = render.PlainRows(page.Lines)
			p.targets, p.liveSecond = page.Targets, page.LiveSecond
		} else {
			p.rows = render.PlainRows(render.ToolResultRows(item, m.opts.Theme, bodyWidth))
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

func (w *childPage) animatingTools() bool {
	return w != nil && w.busy && !w.done() && w.doc.HasToolAnimation()
}

// inspectorView lays out the title, scrollable body and footer.
func (m *Model) inspectorView() []string {
	left, width := m.inspectorContentBounds()
	h := m.height
	if p := m.inspector.plugin; p != nil && !m.freezing(selPane, m.cur.id) {
		lines, g := m.renderPluginPanel(p, width, h)
		g.x = left
		p.panel.geom = g
		if len(lines) >= 2 {
			lines = lines[1 : len(lines)-1]
		} else {
			lines = nil
		}
		m.inspector.rows = render.PlainRows(lines)
		m.adoptRows(selPane, m.inspector.rows)
	}
	rows := m.inspectorRows()
	count := inspectorRowCount(rows)
	th := m.opts.Theme
	title := m.inspector.title
	w := m.inspector.child
	if w != nil && !w.flat {
		if w.conversation() {
			title = m.tr("Read-only · ", "只读 · ") + title
		} else {
			title = m.tr("Brief details · ", "简要详情 · ") + title
		}
	}
	if m.inspectorHasBack() {
		title = m.inspectorBackLabel() + " · " + title
	}
	title = line(title)
	if rect, ok := m.inspectorCloseRect(); ok {
		title = fit(title, rect.x-left) + paint(m.inspectorCloseButton(), m.inspectorButtonColor(rect))
	}
	out := []string{title}
	top := m.inspectorBodyTop()
	animate := w.animatingTools()
	var button hitRect
	showButton := false
	copyRow, copyAt := -1, render.MessageAction{}
	if m.side.pointerKnown {
		_, button, showButton = m.paneInspectBlock(m.side.pointerX, m.side.pointerY)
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
			if animate {
				line = w.doc.AnimateToolRow(row-w.head, line, th, m.frame)
			}
			line = m.docHighlight(selPane, rows, row, line)
			if row == copyRow {
				line = render.HoverCopy(line, copyAt.Start, copyAt.End, th)
			}
			if showButton && button.y == i+top {
				x := button.x - left
				line = backdrop(line, 0, x) + paint(m.toolInspectButton(), m.inspectorButtonColor(button)) + backdrop(line, x+button.w, max(x+button.w, ansi.StringWidth(line)))
			}
		}
		out = append(out, line)
	}
	if h > top && (w == nil || !w.flat) && m.inspector.plugin == nil {
		status := fmt.Sprintf(m.tr("%d–%d / %d · wheel · esc", "%d–%d / %d · 滚轮 · esc"), min(count, m.inspector.offset+1), min(count, m.inspector.offset+m.inspectorBodyHeight()), count)
		if w.conversation() {
			switch {
			case w.halted:
				status = m.tr("Disconnected", "连接已断开") + " · " + status
			case w.failed:
				status = m.tr("Read failed", "读取失败") + " · " + status
			case w.status != "":
				status = line(w.status) + " · " + status
			case w.ended:
				status = m.tr("Ended", "已结束") + " · " + status
			case w.busy:
				status = m.tr("Running", "运行中") + " · " + status
			}
		}
		out = append(out, paint(status, th.Muted))
	}
	out = fitRows(out, width, h)
	if h > 1 && m.canReadRecording() {
		out[h-1] = paint(clip(m.tr("F8 · Full recording", "F8 · 完整记录"), width), th.Accent)
	}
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

func (m *Model) inspectorHasBack() bool {
	return m.inspector.parent != nil || m.inspector.plugin != nil && m.inspector.plugin.panel.detail
}

// inspectorBackTarget is the "← Back" label of a nested page's title.
func (m *Model) inspectorBackTarget(x, y int) bool {
	if !m.inspectorHasBack() || !m.inspectorContains(x, y) || !m.pointerInteractive() || y != 0 {
		return false
	}
	start, _ := m.inspectorContentBounds()
	return x >= start && x < start+ansi.StringWidth(m.inspectorBackLabel())
}

// paneDocCell maps a screen cell in the pane's body to a document cell of
// the open recording (column, row); false outside the document.
func (m *Model) paneDocCell(x, y int) (col, row int, ok bool) {
	w := m.inspector.child
	top := m.inspectorBodyTop()
	if !w.conversation() || w.flat || !w.loaded || !m.inspectorContains(x, y) || y < top || y >= top+m.inspectorBodyHeight() {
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
	w := m.inspector.child
	return inspectSurface{
		doc: &w.doc, top: max(0, m.inspector.offset-w.head), height: m.inspectorBodyHeight(),
		tool: func(id string) bool {
			it, ok := w.item(id)
			return ok && render.IsTool(it.Role)
		},
		frame: &w.frame, bottom: &w.bottom, width: w.docWidth, theme: w.docTheme,
	}
}

// paneInspectBlock locates a tool card's " View ↗ " button in the open
// recording using screen coordinates.
func (m *Model) paneInspectBlock(x, y int) (render.Block, hitRect, bool) {
	col, row, ok := m.paneDocCell(x, y)
	if !ok || m.sel.dragging || !m.pointerInteractive() || m.top() != nil {
		return render.Block{}, hitRect{}, false
	}
	w := m.inspector.child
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

// paneTarget reports what a click at (x, y) in the open recording does:
// open raw tool details or fold a block.
func (m *Model) paneTarget(x, y int) (b render.Block, open, fold bool) {
	if b, rect, ok := m.paneInspectBlock(x, y); ok && rect.contains(x, y) {
		return b, true, false
	}
	_, row, ok := m.paneDocCell(x, y)
	if !ok {
		return render.Block{}, false, false
	}
	w := m.inspector.child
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
	if p := m.inspector.plugin; p != nil {
		p.panel.focused = true
	}
	switch {
	case m.inspectorCloseTarget(v.X, v.Y):
		p := m.inspector.plugin
		m.closeInspector()
		if p != nil {
			return m.closePopup(p), true
		}
	case m.inspectorBackTarget(v.X, v.Y):
		m.backInspector()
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

// paneTap is a click in the pane's body: a local control, a file
// or link (released only) or a fold of the open recording.
func (m *Model) paneTap(x, y int, released bool) tea.Cmd {
	if m.recordingTarget(x, y) {
		return m.openRecording()
	}
	if !m.inspectorContains(x, y) {
		return nil
	}
	if p := m.inspector.plugin; p != nil {
		g := p.panel.geom
		p.panelClick(g, x-g.x, y)
		return nil
	}
	if item, _, ok := m.inspectedTool(); ok && m.inspector.needsDetails(&item) {
		return m.loadInspectorDetails(m.cur)
	}
	if b, ok := m.displayTarget(x, y); ok {
		return m.tapDisplay(b)
	}
	b, open, fold := m.paneTarget(x, y)
	if open {
		m.openNested(b)
		return nil
	}
	if raw, ok := m.paneTargetAt(x, y); ok && released {
		return m.clickTarget(raw, m.cur.cwd)
	}
	if fold {
		// Fold the block at this document row.
		w := m.inspector.child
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
	if p := m.inspector.plugin; p != nil {
		g := p.panel.geom
		p.panelWheel(g, x-g.x, y, delta)
		return true
	}
	m.scrollInspector(delta)
	return true
}

func (m *Model) scrollInspector(delta int) {
	rows := m.inspectorRows()
	bottom := max(0, inspectorRowCount(rows)-m.inspectorBodyHeight())
	m.inspector.offset = min(max(0, m.inspector.offset+delta), bottom)
	if w := m.inspector.child; w.conversation() {
		w.follow = delta > 0 && m.inspector.offset >= bottom
	}
}

// inspectorPointer: the pane's targets show a hand.
func (m *Model) inspectorPointer(x, y int) bool {
	if m.recordingTarget(x, y) {
		return true
	}
	if m.inspectorCloseTarget(x, y) || m.inspectorBackTarget(x, y) {
		return true
	}
	if p := m.inspector.plugin; p != nil {
		g := p.panel.geom
		col := x - g.x
		if _, _, ok := p.panel.controlAt(g, col, y); ok {
			return true
		}
		if y == 1 {
			if _, ok := filterTabAt(p.panel.hits, col); ok {
				return true
			}
		}
		i := y - g.optionY + p.panel.top - len(p.panel.blocks)
		return col >= 0 && col < g.optionRight && y >= g.optionY && y < g.optionY+g.rows &&
			i >= 0 && i < len(p.panel.items()) && (!p.panel.detail || p.panel.split())
	}
	if _, ok := m.displayTarget(x, y); ok {
		return true
	}
	if _, ok := m.paneTargetAt(x, y); ok {
		return true
	}
	_, open, fold := m.paneTarget(x, y)
	return open || fold
}

// The focused pane owns its scrolling and view shortcuts, never the
// corresponding state of the main transcript.
func (m *Model) inspectorToggle(match func(string) bool) bool {
	w := m.inspector.child
	item, _, ok := m.inspectedTool()
	if !ok || !m.inspectorFullscreen() && !(m.side.pointerKnown && m.inspectorContains(m.side.pointerX, m.side.pointerY)) {
		return false
	}
	if w != nil && w.flat || w == nil && item.Display != nil {
		switch {
		case match("tui.altScreen.pageUp"):
			m.scrollInspector(-max(1, m.inspectorBodyHeight()-1))
		case match("tui.altScreen.pageDown"):
			m.scrollInspector(max(1, m.inspectorBodyHeight()-1))
		case match("tui.altScreen.top"):
			m.scrollInspector(-inspectorRowCount(m.inspectorRows()))
		case match("tui.altScreen.bottom"):
			m.scrollInspector(inspectorRowCount(m.inspectorRows()))
		case match("mogu.tools.toggle"):
			// No foldable tool cards here.
		case match("app.thinking.toggle"):
			if w.conversation() {
				w.toggleThinking()
			}
		default:
			return false
		}
		return true
	}
	if !w.conversation() {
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
	tool        func(id string) bool
	frame       **render.Block
	bottom      *int
	// width and theme of the layout locate borderless (style2/style3) cards.
	width int
	theme config.Theme
}

// at returns the block whose button is revealed near document cell (col,
// row) and the button in document coordinates. Blocks are published in row
// order with child sessions right after their tool; only the block at this
// row (or its enclosing tool) can show a button.
func (s inspectSurface) at(col, row, buttonW int) (render.Block, hitRect, bool) {
	blocks := s.doc.Blocks
	i := blockAtOrBefore(blocks, row)
	if i < 0 || row >= blocks[i].End {
		return render.Block{}, hitRect{}, false
	}
	action, b := blocks[i], blocks[i]
	if b.InspectorTask != "" {
		parent := b.InspectorParent
		i = sort.Search(i+1, func(i int) bool { return blocks[i].ID == parent || blocks[i].InspectorParent == parent })
		if i >= len(blocks) || blocks[i].ID != parent {
			return render.Block{}, hitRect{}, false
		}
		b = blocks[i]
	}
	left, right, minimal := render.MessageColumns(s.width, s.theme)
	boxed := !minimal && !render.ToolResultGutter(s.theme) && !action.InspectHeader
	top := b.Start
	if boxed {
		top++ // Result frame below the call header.
	}
	buttonRow := action.Start
	if action.InspectorTask == "" && !action.InspectHeader {
		buttonRow = top + 1
	}
	if !b.Expanded || !render.IsTool(b.Role) || row < top || (action.InspectorTask != "" && buttonRow <= top) ||
		row < buttonRow-1 || row > buttonRow+1 || buttonRow < s.top || buttonRow >= s.top+s.height {
		return render.Block{}, hitRect{}, false
	}
	if !s.tool(b.ID) || top < 0 || max(row, buttonRow) >= min(b.End, s.doc.LineCount()) {
		return render.Block{}, hitRect{}, false
	}
	switch {
	case minimal:
		right--
	case !boxed:
		// Call headers and gutter rows sit inside the assistant frame.
		left, right = 0, ansi.StringWidth(s.doc.Line(buttonRow))-3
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
	if !boxed {
		return action, rect, true
	}
	// Cache the enclosing result frame: moving across the tasks of a large
	// display card must not parse the card's borders again and again.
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

// taskRowBlock is the child session row at document row: the whole row opens
// the task like its button, while the card is expanded.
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
		tool: func(id string) bool { _, ok := t.toolIndex(id); return ok }}
	b, rect, ok := surface.at(mx, row, ansi.StringWidth(m.toolInspectButton()))
	if !ok || b.InspectorTask != "" && m.toolControl(t, b) == nil {
		return render.Block{}, hitRect{}, false
	}
	rect.x += l.mainX
	rect.y += l.bodyTop - t.offset
	return b, rect, true
}

// taskRowAt is the child session row under screen cell (x, y) of the main
// transcript.
func (m *Model) taskRowAt(x, y int) (render.Block, bool) {
	_, row, ok := m.transcriptCell(x, y, true)
	if !ok {
		return render.Block{}, false
	}
	b, ok := taskRowBlock(m.cur.doc.Blocks, row)
	return b, ok && m.toolControl(m.cur, b) != nil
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
// behind a full-screen inspector.
func (m *Model) inspectorBlocksKey(k tea.KeyPressMsg, ch string, match func(string) bool) bool {
	if !m.inspectorFullscreen() {
		return false
	}
	return k.Text != "" || match("app.clear") || match("app.editor.external") || match("app.clipboard.pasteImage") ||
		match("app.message.followUp") || match("tui.input.submit") || match("tui.input.tab") || m.opts.Keys.EditorAction(ch, true) != ""
}

func (p *toolInspector) liveTimer() bool {
	return p.liveSecond != 0 || p.child.conversation() && (p.child.doc.LiveSecond != 0 || p.child.loaded && p.child.dirty)
}

// Targets are in pane rows, including any intro before a recording starts.
func (m *Model) displayTarget(x, y int) (render.Block, bool) {
	p := &m.inspector
	targets := p.targets
	flat := p.child != nil && p.child.flat
	if flat {
		targets = p.child.logTargets
	}
	if len(targets) == 0 || !m.inspectorContains(x, y) {
		return render.Block{}, false
	}
	// A replacement may have retired the last frame's template targets
	// between a mouse press and release, including while details load.
	if item, _, ok := m.inspectedTool(); !ok || p.needsDetails(&item) || p.child == nil {
		return render.Block{}, false
	}
	left, width := m.inspectorContentBounds()
	top := m.inspectorBodyTop()
	if x < left || x >= left+width || y < top || y >= top+m.inspectorBodyHeight() {
		return render.Block{}, false
	}
	row := p.offset + y - top
	if i := blockAtOrBefore(targets, row); i >= 0 && row < targets[i].End {
		return targets[i], true
	}
	return render.Block{}, false
}

func (m *Model) tapDisplay(b render.Block) tea.Cmd {
	p := &m.inspector
	if b.Role == "displaySection" {
		maputil.Put(&p.folds, b.ID, !b.Expanded)
		if w := p.child; w != nil && (w.flat || w.conversation()) {
			w.dirty, w.follow = true, false
		}
	}
	// Update schedules ticks before View has laid out newly revealed timers.
	p.liveSecond = -1
	p.cache = inspectorKey{}
	return nil
}
