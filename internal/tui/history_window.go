package tui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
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

type deferredIntent struct {
	index, attempts int
	id              string
	manual, tool    bool
	revision        uint64
	due             time.Time
}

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
	return proto.SessionRef{Session: session, MaxBytes: historyBytes, LazyToolDetails: true}
}

// Only one history read is active in the focused tab. A page and every chunk
// belong to the original revision; no cursor survives a resubscribe.
type historyRead struct {
	revision      uint64
	before, index int
	data          []byte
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
	if t.historyRead != nil {
		return nil
	}
	t.deferred = &deferredIntent{index: -t.snapshot.ItemBase, attempts: 1, revision: t.snapshot.Revision}
	return m.startPage(t)
}

func (m *Model) startPage(t *tab) tea.Cmd {
	t.historyVersion++
	h := &historyRead{revision: t.snapshot.Revision, before: t.snapshot.ItemBase}
	t.historyRead = h
	return m.call(request{method: proto.MethodSessionHistory, session: t.session, tab: t.id, version: t.historyVersion}, proto.SessionHistoryParams{Session: t.session, Revision: h.revision, Before: h.before, MaxBytes: olderPageBytes})
}

func (m *Model) loadHistoryItem(arg string) tea.Cmd {
	t := m.current()
	n, err := strconv.Atoi(strings.TrimSpace(arg))
	base := t.snapshot.ItemBase
	if err != nil || n <= base || n-base > len(t.snapshot.Items) || t.snapshot.Items[n-1-base].DeferredBytes == 0 {
		return m.warn(m.tr("Use /load-item with the number on a large item's placeholder", "请使用 /load-item 加大条目占位提示上的编号"))
	}
	if !t.ready || m.conn == nil || t.historyRead != nil {
		return nil
	}
	t.deferred = &deferredIntent{index: n - 1, id: t.snapshot.Items[n-1-base].ID, manual: true, revision: t.snapshot.Revision}
	delete(t.historyFailed, historyTarget{n - 1, t.deferred.id})
	t.dirty = true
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

// Detail reads share the chunk cursor and revision retry policy with large
// messages. Unlike a deferred marker, a tool requires an explicit open.
func (m *Model) loadToolDetails(t *tab, id string) tea.Cmd {
	i, ok := t.toolIndex(id)
	if !ok || !t.snapshot.Items[i].ToolSummary || t != m.cur || !t.ready || m.conn == nil {
		return nil
	}
	index := t.snapshot.ItemBase + i
	id = t.snapshot.Items[i].ID
	delete(t.historyFailed, historyTarget{index, id})
	t.dirty = true
	if t.deferred != nil && t.deferred.manual {
		return nil // already reading; pollDeferred services other open cards next
	}
	t.deferred = &deferredIntent{index: index, id: id, manual: true, tool: true, revision: t.snapshot.Revision}
	return m.startDeferred(t)
}

// Ctrl+O opens all groups, but it must not download an entire conversation.
// Only a visible, explicitly expanded child (or an open pane) needs data.
func (m *Model) openToolSummary(t *tab) (string, bool) {
	pending := func(id string) bool {
		i, ok := t.toolIndex(id)
		return ok && t.snapshot.Items[i].ToolSummary && !t.historyFailed[historyTarget{t.snapshot.ItemBase + i, t.snapshot.Items[i].ID}]
	}
	if p := &m.inspector; p.tabID == t.id && p.parent == nil && p.itemID != "" && pending(p.itemID) {
		return p.itemID, true
	}
	if t.dirty || !t.expanded && len(t.folds) == 0 {
		return "", false
	}
	top, height := m.historyViewport(t)
	if height == 0 {
		return "", false
	}
	blocks := t.doc.Blocks
	for i := max(0, blockAtOrBefore(blocks, top)); i < len(blocks) && blocks[i].Start < top+height; i++ {
		b := blocks[i]
		if b.End > top && b.Expanded && render.IsTool(b.Role) && pending(b.ID) {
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

func (t *tab) failHistoryTarget() {
	if d := t.deferred; d != nil {
		if t.historyFailed == nil {
			t.historyFailed = make(map[historyTarget]bool)
		}
		t.historyFailed[historyTarget{d.index, d.id}] = true
	}
	t.historyRead, t.deferred, t.dirty = nil, nil, true
}

func (d *deferredIntent) matches(s *proto.Snapshot) bool {
	if d.index < 0 {
		return -d.index == s.ItemBase
	}
	i := d.index - s.ItemBase
	if i < 0 || i >= len(s.Items) || d.id == "" && d.revision != s.Revision {
		return false
	}
	it := s.Items[i]
	return it.ID == d.id && it.ToolSummary == d.tool && (d.tool || it.DeferredBytes > 0)
}

// Keep the intent, never the partial bytes, across revision changes. This is
// driven by the existing UI clock; token streams do not spawn per-patch timers.
func (m *Model) pollDeferred(now time.Time) tea.Cmd {
	t := m.cur
	if t == nil || !t.ready || m.conn == nil {
		return nil
	}
	d := t.deferred
	if d != nil && d.tool {
		id := summaryID(d.id, d.index)
		if !t.toolExpanded(id) && (m.inspector.tabID != t.id || m.inspector.itemID != id) {
			// Closing the last consumer stops the next chunk or quiet retry.
			t.historyRead, t.deferred, d, t.dirty = nil, nil, nil, true
		}
	}
	if t.historyRead != nil {
		return nil
	}
	if d != nil && !d.matches(&t.snapshot) {
		t.deferred, d = nil, nil
	}
	if d != nil && d.attempts >= maxDeferredAttempts {
		t.failHistoryTarget()
		return nil
	}
	if d != nil && d.revision != t.snapshot.Revision {
		d.revision, d.due = t.snapshot.Revision, now.Add(deferredQuiet)
	}
	if d == nil || !d.manual {
		if id, ok := m.openToolSummary(t); ok {
			return m.loadToolDetails(t, id)
		}
		if t.dirty {
			return nil
		} // next UI tick uses the freshly rendered layout
		target, ok := m.nearHistory(t)
		if !ok {
			t.deferred = nil
			return nil
		}
		if d == nil || d.index != target.index || d.id != target.id {
			d = &deferredIntent{index: target.index, id: target.id, revision: t.snapshot.Revision, due: now.Add(deferredQuiet)}
			t.deferred = d
		}
	}
	if now.Before(d.due) {
		return nil
	}
	if d.index < 0 {
		d.attempts++
		return m.startPage(t)
	}
	return m.startDeferred(t)
}

func (m *Model) startDeferred(t *tab) tea.Cmd {
	t.deferred.due = time.Time{}
	t.deferred.attempts++
	t.historyVersion++
	t.historyRead = &historyRead{revision: t.snapshot.Revision, index: t.deferred.index}
	return m.nextHistoryChunk(t)
}

func (m *Model) nextHistoryChunk(t *tab) tea.Cmd {
	h := t.historyRead
	return m.call(request{method: proto.MethodSessionItemChunk, session: t.session, tab: t.id, version: t.historyVersion}, proto.SessionItemChunkParams{Session: t.session, Index: h.index, Revision: h.revision, Offset: len(h.data)})
}

func (m *Model) historyOwner(r request, t *tab) bool {
	return t != nil && t == m.cur && t.ready && t.session == r.session && t.historyRead != nil && t.historyVersion == r.version && t.historyRead.revision == t.snapshot.Revision
}

func (m *Model) historyReply(r request, t *tab, raw json.RawMessage) tea.Cmd {
	if !m.historyOwner(r, t) {
		return nil
	}
	h := t.historyRead
	if r.method == proto.MethodSessionHistory {
		p, err := decode[proto.SessionHistoryPage](raw)
		if err == nil && p.Revision == h.revision && h.before == t.snapshot.ItemBase && p.ItemBase >= 0 && p.ItemBase < h.before && len(p.Items) == h.before-p.ItemBase {
			t.captureHistoryAnchor()
			for i := range p.Items {
				p.Items[i].Freeze()
				t.countHistoricalEcho(p.Items[i])
			}
			t.snapshot.ItemBase = p.ItemBase
			t.snapshot.Items = append(p.Items, t.snapshot.Items...)
			t.historyRead, t.deferred, t.dirty = nil, nil, true
			return nil
		}
	} else {
		p, err := decode[proto.SessionItemChunk](raw)
		i := h.index - t.snapshot.ItemBase
		if err == nil && p.Revision == h.revision && i >= 0 && i < len(t.snapshot.Items) {
			placeholder := t.snapshot.Items[i]
			validSize := p.Next <= placeholder.DeferredBytes && p.Done == (p.Next == placeholder.DeferredBytes)
			if placeholder.ToolSummary {
				// No advertised total. Bound accumulation to the client's full
				// message limit and require forward progress on every chunk.
				validSize = t.deferred != nil && t.deferred.tool && p.Next <= 128<<20
			}
			if len(p.Data) > 0 && p.Next == len(h.data)+len(p.Data) && validSize {
				h.data = append(h.data, p.Data...)
				if !p.Done {
					// The reader may have moved on while this chunk was in flight.
					// Don't drain an off-screen large item before serving the
					// new viewport. Manual recovery is intentionally not gated.
					if d := t.deferred; d != nil && !d.manual && !m.markerNearViewport(t, h.index) {
						t.historyRead, t.deferred = nil, nil
						return nil
					}
					return m.nextHistoryChunk(t)
				}
				item, err := decode[view.Item](h.data)
				// An unusually large ID can itself be omitted from the marker.
				validTool := !placeholder.ToolSummary || (item.Role == placeholder.Role && !item.Running && (placeholder.ToolID == "" || item.ToolID == placeholder.ToolID))
				if err == nil && validTool && (placeholder.ID == "" || item.ID == placeholder.ID) && item.DeferredBytes == 0 && !item.ToolSummary {
					item.Freeze()
					t.captureHistoryAnchor()
					if t.historyAnchor != nil && t.historyAnchor.id == markerID(h.index) {
						t.historyAnchor.id = item.ID
					}
					if placeholder.ToolSummary && placeholder.ID == "" {
						// Preserve the open card and group when restoring a clipped ID.
						for _, prefix := range []string{"", "tool-group:"} {
							if open, ok := t.folds[prefix+markerID(h.index)]; ok {
								t.folds[prefix+item.ID] = open
								delete(t.folds, prefix+markerID(h.index))
							}
						}
					}
					t.snapshot.Items[i] = item
					t.countHistoricalEcho(item)
					t.historyRead, t.deferred, t.dirty = nil, nil, true
					return nil
				}
			}
		}
	}
	t.failHistoryTarget()
	return nil
}

// Revealing an older user message is not acknowledgement of a local prompt.
func (t *tab) countHistoricalEcho(it view.Item) {
	if t.echo != nil && it.Role == "user" && strings.TrimSpace(it.Text) == t.echo.text {
		t.echo.base++
	}
}

// Keep protocol placeholders unmodified in the snapshot (patches address
// those items by ID), and show a small, actionable notice in the transcript.
func (m *Model) historyDisplayItems(t *tab) []view.Item {
	items := t.items()
	var out []view.Item
	t.hasHistoryMarkers = false
	if base := t.snapshot.ItemBase; base > 0 && t.historyFailed[historyTarget{index: -base}] {
		out = append(make([]view.Item, 0, len(items)+1), view.Item{Role: "historyMarker", Text: m.tr("Scroll up to retry earlier messages", "向上滚动以重试加载更早的消息")})
	}
	segment := ""
	for i, it := range items {
		if it.SegmentID != "" && it.SegmentID != segment {
			segment = it.SegmentID
			if out == nil {
				out = append(make([]view.Item, 0, len(items)+1), items[:i]...)
			}
			caption := m.tr("Source · ", "来源 · ") + line(it.Source)
			if evidence := m.handoffCaption(it.HandoffSummary()); evidence != "" {
				caption += " · " + evidence
			}
			out = append(out, view.Item{ID: "mogu:source:" + segment, Role: "history", Text: caption})
		}
		if it.HistoryGap != "" {
			it.Role = "history"
			it.Text = m.tr("History unavailable · ", "历史不可用 · ") + line(it.HistoryGap)
		}
		if it.ToolSummary {
			index := t.snapshot.ItemBase + i
			it.ID = summaryID(it.ID, index)
			if t.toolExpanded(it.ID) {
				if t.historyFailed[historyTarget{index, items[i].ID}] {
					it.Text = m.tr("Load failed · reopen to retry", "加载失败 · 重新展开以重试")
				} else if d := t.deferred; d != nil && d.tool && d.index == index && d.id == items[i].ID {
					it.Text = m.tr("Loading…", "加载中…")
				}
			}
			if out == nil && (it.ID != items[i].ID || it.Text != items[i].Text) {
				out = append(make([]view.Item, 0, len(items)), items[:i]...)
			}
		}
		if it.DeferredBytes > 0 {
			t.hasHistoryMarkers = true
			if out == nil {
				out = append(make([]view.Item, 0, len(items)), items[:i]...)
			}
			index := t.snapshot.ItemBase + i
			text := m.tr("Loading…", "加载中…")
			if t.historyFailed[historyTarget{index, it.ID}] {
				text = fmt.Sprintf(m.tr("Retry with /load-item %d", "使用 /load-item %d 重试"), index+1)
			}
			it = view.Item{ID: markerID(index), Role: "historyMarker", MessageIndex: it.MessageIndex, Text: text}
		}
		if out != nil {
			out = append(out, it)
		}
	}
	if out == nil {
		return items
	}
	return out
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
			t.historyMarkers = append(t.historyMarkers, historyMarker{historyTarget{n, t.snapshot.Items[i].ID}, b.Start})
		}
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
