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

func (h *handle) subscribeWindow(snap *proto.Snapshot, budget int, lazy bool) *transcriptWindow {
	w := &transcriptWindow{budget: pageBudget(budget), lazyToolDetails: lazy}
	page := h.historySlice(len(snap.Items), w.budget, maxHistoryItems, lazy)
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
	return 2+h.encodedItems+len(h.snapshot.Items) <= 8<<20
}

func (h *handle) historyPage(before, budget int, lazy bool) proto.SessionHistoryPage {
	limit := maxHistoryItems
	if budget > defaultHistoryBytes {
		limit = maxOlderItems
	}
	return h.historySlice(before, budget, limit, lazy)
}

// The full-size cache belongs to the original items, never their summaries.
func (h *handle) windowItem(index, budget int, lazy bool) (view.Item, int) {
	item := h.snapshot.Items[index]
	if lazy && summarizeTool(item) {
		return toolSummary(item, budget)
	}
	return item, h.itemSize(index)
}

func (h *handle) historySlice(before, budget, limit int, lazy bool) proto.SessionHistoryPage {
	page := proto.SessionHistoryPage{Revision: h.snapshot.Revision, ItemBase: before, Items: []view.Item{}}
	used := 2 // JSON []
	for page.ItemBase > 0 && len(page.Items) < limit {
		i := page.ItemBase - 1
		item, n := h.windowItem(i, budget, lazy)
		if n+2 > budget {
			item = deferredItem(item, n, budget)
			n = len(marshal(item))
		}
		if len(page.Items) > 0 {
			used++
		} // comma
		if used+n > budget {
			break
		}
		page.Items = append(page.Items, item)
		page.ItemBase = i
		used += n
	}
	slices.Reverse(page.Items)
	return page
}

func (h *handle) historyRequest(p *peer, f proto.Frame) {
	w := h.subs[p]
	var result any
	var err error
	if w == nil {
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
				result = h.historyPage(opts.Before, budget, w.lazyToolDetails)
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
		var err error
		w.chunk, err = json.Marshal(h.snapshot.Items[opts.Index])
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
	var frames [metaVariants]outgoing
	var reset outgoing
	var checkedFull, tooLarge bool
	for peer, w := range h.subs {
		p, frame := patch, &frames[0]
		if p.Meta != nil {
			if v := h.metaVisibility(peer); v != 0 {
				m := h.projectMeta(*p.Meta, v)
				p.Meta, frame = &m, &frames[v]
			}
		}
		if w == nil && h.segmented() && (p.Items != nil || len(p.Deltas) != 0) {
			if !checkedFull {
				tooLarge = !h.fullTimelineFits()
				checkedFull = true
			}
			if tooLarge {
				h.removeSubscriber(peer)
				peer.send(event(proto.EventSessionClosed, proto.SessionClosed{Session: h.id, Reason: "history_too_large"}))
				continue
			}
		}
		if w != nil {
			w.chunk = nil
			if !h.prepareWindowPatch(&p, w) {
				w.rememberTail(0, nil)
				if q, ok := h.deferredTailPatch(patch, p, w); ok {
					peer.send(event(proto.EventSessionPatch, q))
					continue
				}
				if reset.data == nil {
					reset = event(proto.EventSessionPatch, proto.Patch{WindowReset: true, Session: p.Session, Revision: p.Revision})
				}
				peer.send(reset)
				continue
			}
			if p.Items != nil {
				w.rememberTail(p.Items.Start, p.Items.Items)
			}
			if p.Items != patch.Items {
				// A projected suffix is specific to this window and metadata view.
				peer.send(event(proto.EventSessionPatch, p))
				continue
			}
		}
		if frame.data == nil {
			*frame = event(proto.EventSessionPatch, p)
		}
		peer.send(*frame)
	}
}

// Streaming a single oversized final item is common, whether by append deltas
// or by whole-item replacements of a running tool. Replace just its marker,
// rather than resubscribing for every update. The original patch must change
// only that final item, so every earlier item in the client window stays exact.
// Any other oversized change, including a summary or several items, resets.
func (h *handle) deferredTailPatch(orig, p proto.Patch, w *transcriptWindow) (proto.Patch, bool) {
	last := len(h.snapshot.Items) - 1
	switch {
	case orig.Items == nil && len(orig.Deltas) == 1 && orig.Deltas[0].Index == last:
	case orig.Items != nil && len(orig.Deltas) == 0 && orig.Items.Start == last && len(orig.Items.Items) == 1:
	default:
		return p, false
	}
	item := h.snapshot.Items[last]
	if w.lazyToolDetails && summarizeTool(item) {
		return p, false
	}
	n := h.itemSize(last)
	if n+2 <= w.budget {
		return p, false
	}
	marker := deferredItem(item, n, w.budget)
	if len(marshal(marker))+2 > w.budget {
		return p, false
	}
	p.Deltas = nil
	p.Items = &proto.ItemsPatch{Start: last, Items: []view.Item{marker}}
	return p, true
}

func (h *handle) prepareWindowPatch(p *proto.Patch, w *transcriptWindow) bool {
	// publish emits ascending deltas followed by an optional suffix. A delta
	// to a summary must invalidate even an already expanded client copy.
	if w.lazyToolDetails {
		for i, d := range p.Deltas {
			if summarizeTool(h.snapshot.Items[d.Index]) {
				p.Deltas = p.Deltas[:i]
				p.Items = &proto.ItemsPatch{Start: d.Index, Items: h.snapshot.Items[d.Index:]}
				break
			}
		}
	}
	budget := w.budget
	used := 2
	if a := p.Items; a != nil {
		if len(a.Items) > maxHistoryItems {
			return false
		}
		for i := range a.Items {
			item, n := h.windowItem(a.Start+i, budget, w.lazyToolDetails)
			if item.ToolSummary {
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
	for _, d := range p.Deltas {
		completeTail := w.fullTailEnd == d.Index+1 && w.fullTailID == d.ID
		if (!completeTail && h.itemSize(d.Index)+2 > budget) || len(d.Text)+len(d.Thinking) > budget {
			return false
		}
		used += len(marshal(d)) + 1
		if used > budget {
			return false
		}
	}
	return true
}
