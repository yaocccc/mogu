package tui

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Keep initial subscriptions and live patches light. A reader scrolling
// back explicitly requests a larger page without changing the live window.
const historyBytes = 64 << 10
const olderPageBytes = 256 << 10

// Coalesce automatic reads at a quiet revision.
const deferredQuiet = 350 * time.Millisecond
const maxDeferredAttempts = 4

// Negative indices represent the page before -index; all other indices are
// absolute snapshot positions, independent of prepends.
type historyTarget struct {
	index int
	id    string
}
type historyMarker struct {
	historyTarget
	row int
}

func windowSubscription(session string) proto.SessionRef {
	return proto.SessionRef{Session: session, MaxBytes: historyBytes, LazyToolDetails: true, ToolDisplay: true}
}

// Only the focused tab can have a pending request. A revision change
// preserves the user's target, never a partial chunk from the old revision.
type deferredIntent struct {
	historyTarget
	attempts        int
	manual, pending bool
	summary         bool // completed tool; no advertised byte count
	card            bool // projected running tool; exact DeferredBytes
	revision        uint64
	due             time.Time
	data            []byte
}

func (d *deferredIntent) cancelRead() {
	if d != nil {
		d.pending, d.data = false, nil
	}
}

func (t *tab) historyItem(i int) historyTarget {
	return historyTarget{t.snapshot.ItemBase + i, t.snapshot.Items[i].ID}
}

func (m *Model) scrollTranscript(delta int) tea.Cmd {
	m.scroll(delta)
	t := m.current()
	if delta < 0 && t.offset == 0 && t.snapshot.ItemBase > 0 {
		t.follow = false // even short windows have a top
		if t.historyFailed[historyTarget{index: -t.snapshot.ItemBase}] {
			return m.previousHistory(t)
		}
	}
	return nil
}

func (m *Model) previousHistory(t *tab) tea.Cmd {
	if t != m.cur || !t.ready || t.snapshot.ItemBase <= 0 || m.conn == nil || m.showDashboard(t) {
		return nil
	}
	t.follow = false // a window shorter than one screen still has a top
	if t.deferred != nil && t.deferred.pending {
		return nil
	}
	t.deferred = &deferredIntent{historyTarget: historyTarget{index: -t.snapshot.ItemBase}, revision: t.snapshot.Revision}
	return m.startDeferred(t)
}

// As with large-message markers, the daemon may omit an oversized ID.
func summaryID(id string, index int) string {
	if id == "" {
		return markerID(index)
	}
	return id
}

func (t *tab) toolExpanded(id string) bool {
	if open, explicit := t.folds[id]; explicit {
		return open
	}
	return t.expanded
}

func deferredCard(it *view.Item) bool {
	return it.DeferredBytes > 0 && it.Running && !it.ToolSummary && it.HistoryGap == "" && render.HasToolCard(it)
}

// Detail reads share the chunk cursor and revision retry policy with large
// messages. Unlike a deferred marker, a tool requires an explicit open.
func (m *Model) loadToolDetails(t *tab, id string) tea.Cmd {
	i, ok := t.toolIndex(id)
	if !ok || !t.snapshot.Items[i].ToolSummary || t != m.cur || !t.ready || m.conn == nil {
		return nil
	}
	return m.readHistoryItem(t, i)
}

// Expanding a live card only reveals its projection. Only the batch
// inspector needs its full payload, never a child recording or a fold.
func (m *Model) loadInspectorDetails(t *tab) tea.Cmd {
	p := &m.inspector
	if p.parent != nil || t != m.cur || !t.ready || m.conn == nil {
		return nil
	}
	i, ok := t.toolIndex(p.itemID)
	if !ok || !p.needsDetails(&t.snapshot.Items[i]) {
		return nil
	}
	return m.readHistoryItem(t, i)
}

func (m *Model) readHistoryItem(t *tab, i int) tea.Cmd {
	target := t.historyItem(i)
	delete(t.historyFailed, target)
	t.dirty = true
	summary, card := t.snapshot.Items[i].ToolSummary, deferredCard(&t.snapshot.Items[i])
	if d := t.deferred; d != nil && d.manual && (summary || card && d.card && d.historyTarget == target) {
		return nil // already reading; pollDeferred services other open summaries next
	}
	t.deferred = &deferredIntent{historyTarget: target, manual: true, summary: summary, card: card, revision: t.snapshot.Revision}
	return m.startDeferred(t)
}

// Ctrl+O opens all groups, but it must not download an entire conversation.
// Only a visible, explicitly expanded child (or an open pane) needs data.
func (m *Model) openToolSummary(t *tab) (string, bool) {
	pending := func(id string) bool {
		i, ok := t.toolIndex(id)
		if !ok || !t.snapshot.Items[i].ToolSummary || t.historyFailed[t.historyItem(i)] {
			return false
		}
		// A row click resolves on release against the held document. Do not
		// replace its parent or actions between the press and the release.
		it := &t.snapshot.Items[i]
		return it.Display == nil || !m.freezing(selTranscript, t.id)
	}
	if p := &m.inspector; p.tabID == t.id && p.parent == nil && p.itemID != "" && pending(p.itemID) {
		return p.itemID, true
	}
	if t.needsLayout() || !t.expanded && len(t.folds) == 0 {
		return "", false
	}
	top, height := m.historyViewport(t)
	if height == 0 {
		return "", false
	}
	blocks := t.doc.Blocks
	for i := max(0, blockAtOrBefore(blocks, top)); i < len(blocks) && blocks[i].Start < top+height; i++ {
		b := blocks[i]
		// A declared default can expose the compact card, but only an
		// explicit expansion or inspector action should read the full payload.
		if b.End > top && b.Expanded && render.IsTool(b.Role) && t.toolExpanded(b.ID) && pending(b.ID) {
			return b.ID, true
		}
	}
	return "", false
}

// Called only with geometry from a rendered revision. Marker rows are in
// document order, so idle clock ticks need not scan the transcript.
func (m *Model) historyViewport(t *tab) (top, height int) {
	height = m.lay.bodyHeight
	if m.lay.fullSide || m.height < 8 || m.showDashboard(t) || m.inspectorFullscreen() {
		return 0, 0
	}
	top = t.offset
	if t.follow {
		top = max(0, t.transcriptLines()-height)
	}
	return top, height
}

func (m *Model) nearHistory(t *tab) (historyTarget, bool) {
	top, height := m.historyViewport(t)
	if height <= 0 {
		return historyTarget{}, false
	}
	first := sort.Search(len(t.historyMarkers), func(i int) bool { return t.historyMarkers[i].row >= top-height })
	best := historyTarget{}
	distance := 4*height + 1
	for _, marker := range t.historyMarkers[first:] {
		if marker.row >= top+2*height {
			break
		}
		d := 2*(marker.row-top) - height
		if d < 0 {
			d = -d
		}
		if d < distance && !t.historyFailed[marker.historyTarget] {
			best, distance = marker.historyTarget, d
		}
	}
	if distance <= 4*height {
		return best, true
	}
	page := historyTarget{index: -t.snapshot.ItemBase}
	lead := render.Variant(t.follow, height, 2*height)
	return page, page.index < 0 && top <= lead && !t.historyFailed[page]
}

func (m *Model) markerNearViewport(t *tab, index int) bool {
	top, h := m.historyViewport(t)
	i := sort.Search(len(t.historyMarkers), func(i int) bool { return t.historyMarkers[i].index >= index })
	return h > 0 && i < len(t.historyMarkers) && t.historyMarkers[i].index == index && t.historyMarkers[i].row >= top-h && t.historyMarkers[i].row < top+2*h
}

func (t *tab) failHistoryTarget() tea.Cmd {
	if d := t.deferred; d != nil {
		maputil.Put(&t.historyFailed, d.historyTarget, true)
	}
	t.deferred, t.dirty = nil, true
	return nil
}

func (d *deferredIntent) matches(s *proto.Snapshot) bool {
	if d.index < 0 {
		return -d.index == s.ItemBase
	}
	i := d.index - s.ItemBase
	if i < 0 || i >= len(s.Items) || d.id == "" && d.revision != s.Revision {
		return false
	}
	it := &s.Items[i]
	if it.ID != d.id || it.ToolSummary != d.summary {
		return false
	}
	if d.summary {
		return it.DeferredBytes == 0 && !it.Running
	}
	return it.DeferredBytes > 0 && deferredCard(it) == d.card
}

// IDs can be omitted for budget reasons. Only restore data matching the
// identity and execution state that the current projection did supply.
func matchesRunningCard(card, item *view.Item) bool {
	return item.Role == card.Role && item.Running && item.Error == card.Error && item.HasResult == card.HasResult &&
		item.Source == card.Source && item.SegmentID == card.SegmentID && item.HistoryGap == "" &&
		(card.ToolID == "" || item.ToolID == card.ToolID) && (card.ToolName == "" || item.ToolName == card.ToolName)
}

// Keep the intent, never the partial bytes, across revision changes. This is
// driven by the existing UI clock; token streams do not spawn per-patch timers.
func (m *Model) pollDeferred(now time.Time) tea.Cmd {
	t := m.cur
	if t == nil {
		return nil
	}
	m.checkHistoryTail(t, now)
	if !t.ready || m.conn == nil {
		return nil
	}
	d := t.deferred
	if d != nil && (d.summary || d.card) {
		id := summaryID(d.id, d.index)
		p := &m.inspector
		needed := p.tabID == t.id && p.itemID == id
		if d.card {
			needed = needed && p.child == nil && p.parent == nil
		} else {
			needed = needed || t.toolExpanded(id)
		}
		if !needed {
			// Closing the last consumer stops the next chunk or quiet retry.
			t.deferred, d, t.dirty = nil, nil, true
		}
	}
	if d != nil && d.pending {
		return nil
	}
	if d != nil && !d.matches(&t.snapshot) {
		t.deferred, d = nil, nil
	}
	if d != nil && d.attempts >= maxDeferredAttempts {
		return t.failHistoryTarget()
	}
	if d != nil && d.revision != t.snapshot.Revision {
		d.revision, d.due = t.snapshot.Revision, now.Add(deferredQuiet)
	}
	if d == nil || !d.manual {
		if id, ok := m.openToolSummary(t); ok {
			return m.loadToolDetails(t, id)
		}
		if t.needsLayout() {
			return nil
		} // next UI tick uses the freshly rendered layout
		target, ok := m.nearHistory(t)
		if !ok {
			t.deferred = nil
			return nil
		}
		if d == nil || d.historyTarget != target {
			d = &deferredIntent{historyTarget: target, revision: t.snapshot.Revision, due: now.Add(deferredQuiet)}
			t.deferred = d
		}
	}
	if now.Before(d.due) {
		return nil
	}
	return m.startDeferred(t)
}

func (m *Model) startDeferred(t *tab) tea.Cmd {
	d := t.deferred
	d.pending, d.due = true, time.Time{}
	d.attempts++
	t.historyVersion++
	if d.index < 0 {
		return m.call(request{method: proto.MethodSessionHistory, session: t.session, tab: t.id, version: t.historyVersion}, proto.SessionHistoryParams{Session: t.session, Revision: d.revision, Before: -d.index, MaxBytes: olderPageBytes})
	}
	return m.nextHistoryChunk(t)
}

func (m *Model) nextHistoryChunk(t *tab) tea.Cmd {
	d := t.deferred
	return m.call(request{method: proto.MethodSessionItemChunk, session: t.session, tab: t.id, version: t.historyVersion}, proto.SessionItemChunkParams{Session: t.session, Index: d.index, Revision: d.revision, Offset: len(d.data)})
}

func (m *Model) historyOwner(r request, t *tab) bool {
	return t != nil && t == m.cur && t.ready && t.session == r.session && t.historyVersion == r.version &&
		t.deferred != nil && t.deferred.pending && t.deferred.revision == t.snapshot.Revision
}

// A group is keyed by its first visible call. A prepend can change that
// key only for the run crossing the page boundary.
func (t *tab) prependFolds(page proto.SessionHistoryPage) {
	if len(t.folds) == 0 && t.historyAnchor == nil {
		return
	}
	tool := func(it *view.Item) bool {
		return render.IsTool(it.Role) && it.HistoryGap == "" && (it.DeferredBytes == 0 || deferredCard(it))
	}
	items := t.snapshot.Items
	i := 0
	for i < len(items) && items[i].DeferredBytes == 0 && items[i].HistoryGap == "" && render.HiddenItem(&items[i], t.thinking) {
		i++
	}
	if i == len(items) || !tool(&items[i]) {
		return
	}
	first := -1
	for j := len(page.Items) - 1; j >= 0; j-- {
		it := &page.Items[j]
		if it.SegmentID != items[i].SegmentID {
			break
		}
		if tool(it) {
			first = j
		} else if it.DeferredBytes != 0 || it.HistoryGap != "" || !render.HiddenItem(it, t.thinking) {
			break
		}
	}
	if first < 0 {
		return
	}
	from := summaryID(items[i].ID, t.snapshot.ItemBase+i)
	to := summaryID(page.Items[first].ID, page.ItemBase+first)
	for _, prefix := range []string{"tool-group:", "tool-earlier:"} {
		if open, ok := t.folds[prefix+from]; ok {
			delete(t.folds, prefix+from)
			t.folds[prefix+to] = open
		}
		if a := t.historyAnchor; a != nil && a.id == prefix+from {
			a.id = prefix + to
		}
	}
}

func (m *Model) historyReply(r request, t *tab, raw json.RawMessage) tea.Cmd {
	if !m.historyOwner(r, t) {
		return nil
	}
	d := t.deferred
	if r.method == proto.MethodSessionHistory {
		p, err := decode[proto.SessionHistoryPage](raw)
		before := -d.index
		if err != nil || p.Revision != d.revision || before != t.snapshot.ItemBase || p.ItemBase < 0 || p.ItemBase >= before || len(p.Items) != before-p.ItemBase {
			return t.failHistoryTarget()
		}
		t.captureHistoryAnchor()
		for i := range p.Items {
			p.Items[i].Freeze()
		}
		t.prependFolds(p)
		t.snapshot.ItemBase = p.ItemBase
		t.snapshot.Items = append(p.Items, t.snapshot.Items...)
	} else {
		p, err := decode[proto.SessionItemChunk](raw)
		i := d.index - t.snapshot.ItemBase
		if err != nil || p.Revision != d.revision || i < 0 || !d.matches(&t.snapshot) || len(p.Data) == 0 || p.Next != len(d.data)+len(p.Data) {
			return t.failHistoryTarget()
		}
		placeholder := t.snapshot.Items[i]
		if placeholder.ToolSummary {
			// No advertised total. Bound accumulation to the full message limit.
			if p.Next > 128<<20 {
				return t.failHistoryTarget()
			}
		} else if p.Next > placeholder.DeferredBytes || p.Done != (p.Next == placeholder.DeferredBytes) {
			return t.failHistoryTarget()
		}
		d.data = append(d.data, p.Data...)
		if !p.Done {
			// Stop automatic downloads that have scrolled off the screen.
			if !d.manual && !m.markerNearViewport(t, d.index) {
				t.deferred = nil
				return nil
			}
			return m.nextHistoryChunk(t)
		}
		item, err := decode[view.Item](d.data)
		// An unusually large ID can itself be omitted from the marker.
		if err != nil || item.DeferredBytes != 0 || item.ToolSummary || placeholder.ID != "" && item.ID != placeholder.ID ||
			placeholder.ToolSummary && (item.Role != placeholder.Role || item.Running || placeholder.ToolID != "" && item.ToolID != placeholder.ToolID) ||
			d.card && !matchesRunningCard(&placeholder, &item) {
			return t.failHistoryTarget()
		}
		if d.card && item.Display == nil {
			// The detail projection may itself exceed its budget. Keep this
			// revision's card, but inspect the actual native payload.
			card := *placeholder.Display
			card.GenericDetail = true
			item.Display = &card
		}
		item.Freeze()
		t.captureHistoryAnchor()
		marker := markerID(d.index)
		if t.historyAnchor != nil && t.historyAnchor.id == marker {
			t.historyAnchor.id = item.ID
		}
		if (placeholder.ToolSummary || d.card) && placeholder.ID == "" {
			// Preserve the open inspector, card and group when restoring a clipped ID.
			if p := &m.inspector; p.tabID == t.id && p.parent == nil && p.itemID == marker && placeholder.Display != nil {
				p.itemID = item.ID
			}
			for _, prefix := range []string{"", "tool-group:", "tool-earlier:"} {
				if open, ok := t.folds[prefix+marker]; ok {
					t.folds[prefix+item.ID] = open
					delete(t.folds, prefix+marker)
				}
			}
		}
		t.snapshot.Items[i] = item
		t.settleEcho()
		// A compact card may carry a child action but not its intro or full
		// call ID. Only start reading once the full item confirms the action.
		if p := &m.inspector; p.tabID == t.id && p.itemID == item.ID && p.task != "" && p.child == nil && p.parent == nil {
			t.deferred, t.dirty = nil, true
			p.child = m.newChildPage(t, item, p.task)
			if p.child == nil {
				p.task = ""
				return nil
			}
			return m.requestChild(p.child)
		}
	}
	t.deferred, t.dirty = nil, true
	return nil
}

// Keep protocol placeholders unmodified in the snapshot (patches address
// those items by ID), and show a small, actionable notice in the transcript.
func (m *Model) historyDisplayItems(t *tab) ([]view.Item, int) {
	m.rememberHistoryTail(t)
	items := t.items()
	// Copy unchanged runs only if we encounter an insertion or replacement.
	var out []view.Item
	start, base := 0, t.snapshot.ItemBase
	insert := func(i int, item view.Item) {
		if out == nil {
			out = make([]view.Item, 0, len(items)+1)
		}
		out = append(out, items[start:i]...)
		out = append(out, item)
		start = i
	}
	t.hasHistoryMarkers = false
	unchanged := 0
	if base > 0 && t.historyFailed[historyTarget{index: -base}] {
		insert(0, view.Item{Role: "historyMarker", Text: m.tr("Scroll up to retry earlier messages", "向上滚动以重试加载更早的消息")})
	} else if t.patched && !t.dirty {
		unchanged = t.patchPrefix
	}
	// A plain prefix has no segment context, markers or substitutions.
	segment := ""
	for i := unchanged; i < len(items); i++ {
		src := &items[i]
		if src.SegmentID != "" && src.SegmentID != segment {
			segment = src.SegmentID
			caption := m.tr("Source · ", "来源 · ") + line(src.Source)
			if evidence := m.handoffCaption(src.HandoffSummary()); evidence != "" {
				caption += " · " + evidence
			}
			insert(i, view.Item{ID: "mogu:source:" + segment, Role: "history", Text: caption})
		}
		if src.HistoryGap == "" && !src.ToolSummary && src.DeferredBytes == 0 {
			continue
		}
		target := historyTarget{base + i, src.ID}
		it := *src
		if it.HistoryGap != "" {
			it.Role = "history"
			it.Text = m.tr("History unavailable · ", "历史不可用 · ") + line(it.HistoryGap)
		}
		if it.ToolSummary {
			it.ID = summaryID(it.ID, target.index)
			if t.toolExpanded(it.ID) {
				if t.historyFailed[target] {
					it.Text = m.tr("Load failed · reopen to retry", "加载失败 · 重新展开以重试")
				} else if d := t.deferred; d != nil && d.summary && d.historyTarget == target {
					it.Text = m.tr("Loading…", "加载中…")
				}
			}
			if it.ID == src.ID && it.Text == src.Text && it.DeferredBytes == 0 && it.Role == src.Role {
				continue
			}
		}
		if deferredCard(src) {
			// This revision already contains the complete card. Keep the wire
			// placeholder intact and out of the viewport-driven chunk reader.
			if it.ID != "" {
				continue
			}
			it.ID = markerID(target.index)
		} else if it.DeferredBytes > 0 {
			t.hasHistoryMarkers = true
			if last := t.historyTail; last != nil && last.historyTarget == target {
				insert(i, last.item)
				start++
				continue
			}
			text := m.tr("Loading…", "加载中…")
			if t.historyFailed[target] {
				text = m.tr("Load failed · reopen the session to retry", "加载失败 · 重新打开会话以重试")
			}
			it = view.Item{ID: markerID(target.index), Role: "historyMarker", MessageIndex: it.MessageIndex, Text: text}
		}
		insert(i, it)
		start++
	}
	t.patchPrefix = 0
	if out != nil {
		return append(out, items[start:]...), unchanged
	}
	if t.echo == nil {
		t.patchPrefix = len(items)
	}
	return items, unchanged
}

func markerID(index int) string { return "mogu:deferred:" + strconv.Itoa(index) }

func (t *tab) indexHistoryMarkers() {
	t.historyMarkers = t.historyMarkers[:0]
	if !t.hasHistoryMarkers {
		return
	}
	for _, b := range t.doc.Blocks {
		if b.Role != "historyMarker" {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(b.ID, "mogu:deferred:"))
		i := n - t.snapshot.ItemBase
		if err == nil && i >= 0 && i < len(t.snapshot.Items) && t.snapshot.Items[i].DeferredBytes > 0 {
			t.historyMarkers = append(t.historyMarkers, historyMarker{t.historyItem(i), b.Start})
		}
	}
	if last := t.historyTail; last != nil && !last.expires.IsZero() {
		t.indexRefreshingTail(last)
	}
}

type historyAnchor struct {
	id         string
	row, lines int
}

func (t *tab) captureHistoryAnchor() {
	if t.follow || t.historyAnchor != nil {
		return
	}
	a := &historyAnchor{lines: t.doc.LineCount()}
	for _, b := range t.doc.Blocks {
		if b.ID != "" && b.End > t.offset {
			a.id, a.row = b.ID, t.offset-b.Start
			break
		}
	}
	t.historyAnchor = a
}

func (t *tab) restoreHistoryAnchor(height int) {
	a := t.historyAnchor
	t.historyAnchor = nil
	if a == nil || t.follow {
		return
	}
	offset := t.offset + t.doc.LineCount() - a.lines
	for _, b := range t.doc.Blocks {
		if a.id != "" && b.ID == a.id {
			offset = b.Start + a.row
			break
		}
	}
	t.offset = max(0, offset)
	// A short first window may have blank rows below its last item. Keep
	// those rows while reading, rather than moving the anchor down-screen.
	t.historyPadding = max(0, t.offset-max(0, t.transcriptLines()-height))
}
