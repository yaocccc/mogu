package daemon

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// The budget bounds the JSON items array, not session metadata or the envelope.
const (
	defaultHistoryBytes = 64 << 10
	maxHistoryBytes     = 256 << 10
	minHistoryBytes     = 1 << 10
	maxHistoryItems     = 100
	maxOlderItems       = 256 // explicit history reads only, never live patches
	itemChunkBytes      = 32 << 10
)

// Owned by the handle goroutine. Keep at most one explicitly requested item
// encoding per window reader, released on completion, revision change or detach.
type transcriptWindow struct {
	budget          int
	lazyToolDetails bool
	toolDisplay     bool // budget zero: full opt-in subscription, no history API
	// A nonzero end identifies the complete tail last sent in a snapshot or replacement.
	fullTailEnd int
	fullTailID  string
	chunkIndex  int
	chunk       []byte
}

func (w *transcriptWindow) rememberTail(start int, items []view.Item) {
	w.fullTailEnd, w.fullTailID = 0, ""
	if n := len(items); n > 0 && items[n-1].DeferredBytes == 0 && !items[n-1].ToolSummary {
		w.fullTailEnd, w.fullTailID = start+n, items[n-1].ID
	}
}

func (h *handle) subscribeWindow(snap *proto.Snapshot, opts proto.SessionRef) *transcriptWindow {
	w := &transcriptWindow{budget: pageBudget(opts.MaxBytes), lazyToolDetails: opts.LazyToolDetails, toolDisplay: opts.ToolDisplay}
	page := h.historySlice(len(snap.Items), w.budget, maxHistoryItems, w)
	snap.ItemBase, snap.Items = page.ItemBase, page.Items
	w.rememberTail(page.ItemBase, page.Items)
	return w
}

func pageBudget(n int) int {
	if n == 0 {
		return defaultHistoryBytes
	}
	return max(minHistoryBytes, min(n, maxHistoryBytes))
}

func (h *handle) itemSize(index int) int {
	if n, ok := h.itemSizes[index]; ok {
		return n
	}
	n := len(marshal(h.snapshot.Items[index]))
	maputil.Put(&h.itemSizes, index, n)
	return n
}

// If an append delta grows a cached item, account for just the new JSON
// string content (and the formerly omitted field), not the full transcript.
func addedStringBytes(field, current, delta string) int {
	if delta == "" {
		return 0
	}
	growth := len(marshal(delta)) - 2
	if len(current) == len(delta) {
		growth += len(field) + len(`,"":""`)
	}
	return growth
}

func (h *handle) advanceItemSizes(p proto.Patch, oldLen int, next []view.Item) {
	h.sizeTracked = h.sizeTracked && h.sizeRevision+1 == p.Revision
	if h.sizeTracked {
		h.sizeRevision = p.Revision
	} else if len(h.itemSizes) == 0 {
		return
	}
	if a := p.Items; a != nil {
		// For sparse window caches, invalidate only the cached indices.
		// Full timeline tracking also needs the byte count of the old suffix.
		if h.sizeTracked || oldLen-a.Start < len(h.itemSizes) {
			for i := a.Start; i < oldLen; i++ {
				if h.sizeTracked {
					h.encodedItems -= h.itemSizes[i]
				}
				delete(h.itemSizes, i)
			}
		} else {
			maps.DeleteFunc(h.itemSizes, func(i, _ int) bool { return i >= a.Start })
		}
		if h.sizeTracked {
			for i := a.Start; i < len(next); i++ {
				n := len(marshal(next[i]))
				h.itemSizes[i] = n
				h.encodedItems += n
			}
		}
	}
	for _, d := range p.Deltas {
		if n, ok := h.itemSizes[d.Index]; ok {
			item := &next[d.Index]
			growth := addedStringBytes("text", item.Text, d.Text) + addedStringBytes("thinking", item.Thinking, d.Thinking)
			h.itemSizes[d.Index] = n + growth
			if h.sizeTracked {
				h.encodedItems += growth
			}
		}
	}
}

// Ordinarily preserve identity. The original item is addressable by absolute
// index and revision even if an unusually large ID or role itself cannot fit.
func deferredItem(item view.Item, n, budget int) view.Item {
	v := view.Item{Source: item.Source, SegmentID: item.SegmentID, HistoryGap: item.HistoryGap, DeferredBytes: n, ID: item.ID, Role: item.Role, MessageIndex: item.MessageIndex, Running: item.Running, HasResult: item.HasResult, Error: item.Error}
	if len(v.Role) > 64 {
		v.Role = ""
	}
	if len(v.ID) > budget || len(marshal(v))+2 > budget {
		v.ID = ""
	}
	v.Display = item.Display
	if v.Display != nil && len(marshal(v))+2 > budget {
		v.Display = nil
	}
	if v.Display == nil {
		return v
	}
	// Clients open tasks and title the card by tool identity. Add each whole
	// identifier only if it fits; never truncate or derive one.
	for _, f := range []struct {
		dst *string
		src string
	}{{&v.ToolName, item.ToolName}, {&v.ToolID, item.ToolID}} {
		if len(f.src) > budget {
			continue
		}
		*f.dst = f.src
		if len(marshal(v))+2 > budget {
			*f.dst = ""
		}
	}
	return v
}

// Leave room for metadata and the wire envelope. Size the sanitized projection,
// never a copy of the raw native transcript.
func (h *handle) fullTimelineFits() bool {
	if !h.sizeTracked || h.sizeRevision != h.snapshot.Revision {
		h.itemSizes = make(map[int]int, len(h.snapshot.Items))
		h.encodedItems = 0
		for i := range h.snapshot.Items {
			h.encodedItems += h.itemSize(i)
		}
		h.sizeRevision, h.sizeTracked = h.snapshot.Revision, true
	}
	return h.timelineFits(0)
}

func (h *handle) timelineFits(extra int) bool {
	return 2+h.encodedItems+extra+len(h.snapshot.Items) <= 8<<20
}

func (h *handle) historyPage(before, budget int, w *transcriptWindow) proto.SessionHistoryPage {
	limit := maxHistoryItems
	if budget > defaultHistoryBytes {
		limit = maxOlderItems
	}
	return h.historySlice(before, budget, limit, w)
}

// The full-size cache belongs to the original items, never their summaries.
func (h *handle) windowItem(index, budget int, w *transcriptWindow) (view.Item, int) {
	item := h.snapshot.Items[index]
	summary := w.lazyToolDetails && summarizeTool(item)
	if w.toolDisplay {
		item.Display = h.toolDisplay(item, summary)
	}
	if summary {
		return toolSummary(item, budget)
	}
	n := h.itemSize(index) + toolDisplayBytes(item.Display)
	if n+2 > budget {
		// A running tool's card can fit even when its complete view did not.
		if item.Display != nil || w.toolDisplay && item.Running && (item.Role == "tool" || item.Role == "toolResult") {
			item.Display = h.toolDisplay(item, true)
		}
		item = deferredItem(item, n, budget)
		n = len(marshal(item))
	}
	return item, n
}

func (h *handle) historySlice(before, budget, limit int, w *transcriptWindow) proto.SessionHistoryPage {
	page := proto.SessionHistoryPage{Revision: h.snapshot.Revision, ItemBase: before, Items: []view.Item{}}
	used := 1 // JSON closing bracket; each item pays for '[' or a comma.
	for page.ItemBase > 0 && len(page.Items) < limit {
		i := page.ItemBase - 1
		item, n := h.windowItem(i, budget, w)
		used += 1 + n
		if used > budget {
			break
		}
		page.Items = append(page.Items, item)
		page.ItemBase = i
	}
	slices.Reverse(page.Items)
	return page
}

func (h *handle) historyRequest(p *peer, f proto.Frame) {
	w := h.subs[p]
	var result any
	var err error
	if w == nil || w.budget == 0 {
		err = problem(proto.CodeBadRequest, "history requires a window subscription")
	} else if f.Method == proto.MethodSessionHistory {
		var opts proto.SessionHistoryParams
		if err = decode(f.Params, &opts); err == nil {
			switch {
			case opts.Revision != h.snapshot.Revision:
				err = problem(proto.CodeConflict, "transcript revision changed")
			case opts.Before < 0 || opts.Before > len(h.snapshot.Items) || opts.MaxBytes < 0:
				err = problem(proto.CodeBadRequest, "invalid history range or budget")
			default:
				budget := w.budget
				if opts.MaxBytes > 0 {
					budget = pageBudget(opts.MaxBytes)
				}
				result = h.historyPage(opts.Before, budget, w)
			}
		}
	} else {
		var opts proto.SessionItemChunkParams
		if err = decode(f.Params, &opts); err == nil {
			switch {
			case opts.Revision != h.snapshot.Revision:
				err = problem(proto.CodeConflict, "transcript revision changed")
			case opts.Index < 0 || opts.Index >= len(h.snapshot.Items) || opts.Offset < 0:
				err = problem(proto.CodeBadRequest, "invalid item index or offset")
			default:
				result, err = h.readItemChunk(w, opts)
			}
		}
	}
	p.reply(f.ID, result, err)
}

func (h *handle) readItemChunk(w *transcriptWindow, opts proto.SessionItemChunkParams) (proto.SessionItemChunk, error) {
	if w.chunk == nil || w.chunkIndex != opts.Index {
		item := h.snapshot.Items[opts.Index]
		if w.toolDisplay {
			item.Display = h.toolDisplay(item, false)
		}
		var err error
		w.chunk, err = json.Marshal(item)
		if err != nil {
			return proto.SessionItemChunk{}, problem(proto.CodeInternal, "cannot encode transcript item")
		}
		w.chunkIndex = opts.Index
	}
	if opts.Offset >= len(w.chunk) {
		return proto.SessionItemChunk{}, problem(proto.CodeBadRequest, "invalid item offset")
	}
	next := opts.Offset + min(itemChunkBytes, len(w.chunk)-opts.Offset)
	v := proto.SessionItemChunk{Revision: h.snapshot.Revision, Data: w.chunk[opts.Offset:next], Next: next, Done: next == len(w.chunk)}
	if v.Done {
		w.chunk = nil
	}
	return v, nil
}

// Keep the encoding cache keyed by both independent metadata restrictions.
// Only the actor computes this view, after the usual identity checks.
type metaVisibility uint8

const (
	hideRouteDialogs metaVisibility = 1 << iota
	readOnlyDraft
	metaVariants
)

func (h *handle) metaVisibility(p *peer) metaVisibility {
	var v metaVisibility
	if !p.nativeDialogsEnabled() && (len(h.routes.dialogs) > 0 || len(h.routes.questions) > 0) {
		v |= hideRouteDialogs
	}
	if h.creation != nil && h.creation.creator != p {
		v |= readOnlyDraft
	}
	return v
}

func (h *handle) projectMeta(m proto.SessionMeta, v metaVisibility) proto.SessionMeta {
	if v&hideRouteDialogs != 0 {
		m = h.withoutRouteDialogs(m)
	}
	if v&readOnlyDraft != 0 {
		// Missing intents alone would still let the client default to next.
		m.ReadOnly, m.Intents = true, nil
	}
	return m
}

func (h *handle) subscriptionMeta(p *peer) proto.SessionMeta {
	return h.projectMeta(h.snapshot.Meta, h.metaVisibility(p))
}

// Legacy peers get the original event. Encode it lazily: a large replacement
// should never need serializing in full just to send window subscribers a reset.
func (h *handle) emitPatch(patch proto.Patch) {
	h.emitProjectedPatch(patch, false)
}

func (h *handle) emitProjectedPatch(patch proto.Patch, refresh bool) {
	// Only share within this revision. Deltas depend on which complete tail
	// the peer received; the encoded event also depends on metadata visibility.
	type windowKey struct {
		budget, tailEnd int
		tailID          string
		lazy, display   bool
		visibility      metaVisibility
	}
	type windowResult struct {
		msg     outgoing
		tailEnd int
		tailID  string
	}
	var shared map[windowKey]windowResult
	if len(h.subs) > 1 && (refresh || patch.Items != nil || len(patch.Deltas) != 0) {
		shared = make(map[windowKey]windowResult)
	}
	var frames, displayFrames [metaVariants]outgoing
	var reset outgoing
	var checkedFull, tooLarge, projected, projectedFull bool
	var withDisplay, fullDisplay proto.Patch
	for peer, w := range h.subs {
		p := patch
		display := w != nil && w.toolDisplay && (refresh || h.extensions.display.registry != nil)
		windowed := w != nil && w.budget > 0
		if display {
			if !projected {
				withDisplay, projected = h.displayPatch(patch, refresh), true
			}
			p = withDisplay
		}
		var v metaVisibility
		if p.Meta != nil {
			v = h.metaVisibility(peer)
		}
		frame := &frames[v]
		if display {
			frame = &displayFrames[v]
		}
		if !windowed && (p.Items != nil || len(p.Deltas) != 0) {
			if !checkedFull {
				tooLarge = h.segmented() && !h.fullTimelineFits()
				checkedFull = true
			}
			if display && !tooLarge {
				if !projectedFull {
					fullDisplay, projectedFull = p, true
					if a := p.Items; a != nil {
						fullDisplay.Items = &proto.ItemsPatch{Start: a.Start, Items: h.projectFull(a.Start, a.Items)}
					}
				}
				p = fullDisplay
			}
			if tooLarge || display && h.segmented() && !h.displayTimelineFits() {
				h.removeSubscriber(peer)
				peer.send(event(proto.EventSessionClosed, proto.SessionClosed{Session: h.id, Reason: "history_too_large"}))
				continue
			}
		}
		var key windowKey
		if windowed {
			w.chunk = nil
			key = windowKey{w.budget, w.fullTailEnd, w.fullTailID, w.lazyToolDetails, display, v}
			if result, ok := shared[key]; ok {
				w.fullTailEnd, w.fullTailID = result.tailEnd, result.tailID
				peer.send(result.msg)
				continue
			}
			if !h.prepareWindowPatch(&p, w) {
				w.rememberTail(0, nil)
				p = proto.Patch{WindowReset: true, Session: p.Session, Revision: p.Revision}
				frame = &reset
			} else if p.Items != nil {
				w.rememberTail(p.Items.Start, p.Items.Items)
				if p.Items != patch.Items || display {
					frame = &outgoing{}
				}
			}
		}
		if frame.data == nil {
			if p.Meta != nil && v != 0 {
				p.Meta = new(h.projectMeta(*p.Meta, v))
			}
			*frame = event(proto.EventSessionPatch, p)
		}
		if shared != nil && windowed {
			shared[key] = windowResult{*frame, w.fullTailEnd, w.fullTailID}
		}
		peer.send(*frame)
	}
}

// Deltas precede the replacement suffix in ascending order. If a client
// needs a marker or summary, send the current suffix from that index. This
// also covers a large running tool followed by other live items.
func (h *handle) prepareWindowPatch(p *proto.Patch, w *transcriptWindow) bool {
	budget, used := w.budget, 2
	for i, d := range p.Deltas {
		completeTail := w.fullTailEnd == d.Index+1 && w.fullTailID == d.ID
		item := h.snapshot.Items[d.Index]
		summary := w.lazyToolDetails && summarizeTool(item)
		fits := completeTail
		if !fits && !summary {
			n := h.itemSize(d.Index)
			if w.toolDisplay {
				n += toolDisplayBytes(h.toolDisplay(item, false))
			}
			fits = n+2 <= budget
		}
		if fits && !summary && len(d.Text)+len(d.Thinking) <= budget {
			if n := len(marshal(d)) + 1; used+n <= budget {
				used += n
				continue
			}
		}
		p.Deltas = p.Deltas[:i]
		p.Items = &proto.ItemsPatch{Start: d.Index, Items: h.snapshot.Items[d.Index:]}
		break
	}
	if a := p.Items; a != nil {
		// Rolling a live stream replaces most of its rows at once. The
		// initial page count would force a reset on every trim even when
		// the entire replacement fits the subscriber's byte budget.
		if len(a.Items) > max(maxHistoryItems, len(h.routes.stream.rows)) {
			return false
		}
		for i := range a.Items {
			item, n := h.windowItem(a.Start+i, budget, w)
			if item.Display != nil || item.ToolSummary || item.DeferredBytes > 0 {
				if p.Items == a {
					p.Items = &proto.ItemsPatch{Start: a.Start, Items: slices.Clone(a.Items)}
				}
				p.Items.Items[i] = item
			}
			used += n
			if i > 0 {
				used++
			}
			if used > budget {
				return false
			}
		}
	}
	return true
}
