package daemon

import (
	"encoding/json"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/session"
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
	toolDisplay     bool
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
	return len(marshal(h.snapshot.Items[index]))
}

// Ordinarily preserve identity. The original item is addressable by absolute
// index and revision even if an unusually large ID or role itself cannot fit.
func deferredItem(item view.Item, n, budget int) view.Item {
	v := view.Item{Source: item.Source, DeferredBytes: n, ID: item.ID, Role: item.Role, MessageIndex: item.MessageIndex, Running: item.Running, HasResult: item.HasResult, Error: item.Error}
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

func (h *handle) historyPage(before, budget int, w *transcriptWindow) proto.SessionHistoryPage {
	limit := maxHistoryItems
	if budget > defaultHistoryBytes {
		limit = maxOlderItems
	}
	return h.historySlice(before, budget, limit, w)
}

func (h *handle) windowItem(index, budget int, w *transcriptWindow) (view.Item, int) {
	item := h.snapshot.Items[index]
	if w.toolDisplay {
		item.Display = h.toolDisplay(item)
	}
	if w.lazyToolDetails && summarizeTool(item) {
		return toolSummary(item, budget)
	}
	n := h.itemSize(index) + toolDisplayBytes(item.Display)
	if def, ok := h.deferredItems[item.ID]; ok {
		item = deferredItem(item, n+def.ExtraBytes, budget)
		return item, len(marshal(item))
	}
	if n+2 > budget {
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
				if w.chunk == nil || w.chunkIndex != opts.Index {
					if def, ok := h.deferredItems[h.snapshot.Items[opts.Index].ID]; ok {
						h.readDeferredItemChunk(p, f.ID, w, opts, def)
						return
					}
				}
				result, err = h.readItemChunk(w, opts)
			}
		}
	}
	p.reply(f.ID, result, err)
}

func (h *handle) readDeferredItemChunk(p *peer, reqID uint64, w *transcriptWindow, opts proto.SessionItemChunkParams, def session.DeferredItem) {
	rev := h.snapshot.Revision
	base := h.snapshot.Items[opts.Index]
	if w.toolDisplay {
		base.Display = h.toolDisplay(base)
	}
	expectedBytes := len(marshal(base)) + def.ExtraBytes
	if opts.Offset >= expectedBytes {
		p.reply(reqID, nil, problem(proto.CodeBadRequest, "invalid item offset"))
		return
	}
	h.ops.Go(func() {
		hydrated, err := def.Load(p.ctx, base)
		var chunk []byte
		if err == nil {
			chunk, err = json.Marshal(hydrated)
			if err == nil && len(chunk) != expectedBytes {
				err = problem(proto.CodeUnavailable, "item payload changed")
			}
		}
		if !h.post(func() {
			if h.retired || h.subs[p] != w {
				p.reply(reqID, nil, logicalUnavailable("session_closed"))
				return
			}
			if h.snapshot.Revision != rev || opts.Index >= len(h.snapshot.Items) || h.snapshot.Items[opts.Index].ID != base.ID {
				p.reply(reqID, nil, problem(proto.CodeConflict, "transcript revision changed"))
				return
			}
			if err != nil {
				p.reply(reqID, nil, problem(proto.CodeUnavailable, "item payload unavailable"))
				return
			}
			w.chunk, w.chunkIndex = chunk, opts.Index
			res, rerr := h.serveItemChunk(w, opts)
			p.reply(reqID, res, rerr)
		}) {
			p.reply(reqID, nil, logicalUnavailable("session_closed"))
		}
	})
}

func (h *handle) readItemChunk(w *transcriptWindow, opts proto.SessionItemChunkParams) (proto.SessionItemChunk, error) {
	if w.chunk == nil || w.chunkIndex != opts.Index {
		item := h.snapshot.Items[opts.Index]
		if w.toolDisplay {
			item.Display = h.toolDisplay(item)
		}
		var err error
		w.chunk, err = json.Marshal(item)
		if err != nil {
			return proto.SessionItemChunk{}, problem(proto.CodeInternal, "cannot encode transcript item")
		}
		w.chunkIndex = opts.Index
	}
	return h.serveItemChunk(w, opts)
}

func (h *handle) serveItemChunk(w *transcriptWindow, opts proto.SessionItemChunkParams) (proto.SessionItemChunk, error) {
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

// Observers of someone else's draft see read-only metadata.
type metaVisibility uint8

const (
	fullMeta metaVisibility = iota
	readOnlyDraft
)

func (h *handle) metaVisibility(p *peer) metaVisibility {
	if h.creation != nil && h.creation.creator != p {
		return readOnlyDraft
	}
	return fullMeta
}

func (h *handle) projectMeta(m proto.SessionMeta, v metaVisibility) proto.SessionMeta {
	if v == readOnlyDraft {
		// Missing intents alone would still let the client default to next.
		m.ReadOnly, m.Intents, m.Actions = true, nil, proto.SessionActions{}
	}
	return m
}

func (h *handle) subscriptionMeta(p *peer) proto.SessionMeta {
	return h.projectMeta(h.snapshot.Meta, h.metaVisibility(p))
}

func (h *handle) emitPatch(patch proto.Patch) {
	h.emitProjectedPatch(patch, false)
}

func (h *handle) emitProjectedPatch(patch proto.Patch, refresh bool) {
	var projected bool
	var withDisplay proto.Patch
	for peer, w := range h.subs {
		p := patch
		if w.toolDisplay && (refresh || h.displayViews != nil) {
			if !projected {
				withDisplay, projected = h.displayPatch(patch, refresh), true
			}
			p = withDisplay
		}
		w.chunk = nil
		if !h.prepareWindowPatch(&p, w) {
			w.rememberTail(0, nil)
			p = proto.Patch{WindowReset: true, Session: p.Session, Revision: p.Revision}
		} else if p.Items != nil {
			w.rememberTail(p.Items.Start, p.Items.Items)
		}
		if p.Meta != nil {
			if v := h.metaVisibility(peer); v != fullMeta {
				p.Meta = new(h.projectMeta(*p.Meta, v))
			}
		}
		peer.send(event(proto.EventSessionPatch, p))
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
		_, isDeferred := h.deferredItems[item.ID]
		summary := w.lazyToolDetails && summarizeTool(item)
		fits := completeTail
		if !fits && !summary && !isDeferred {
			n := h.itemSize(d.Index)
			if w.toolDisplay {
				n += toolDisplayBytes(h.toolDisplay(item))
			}
			fits = n+2 <= budget
		}
		if fits && !summary && !isDeferred && len(d.Text)+len(d.Thinking) <= budget {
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
		limit := max(maxHistoryItems, len(h.routes.stream.rows))
		if f := h.routes.live.frame; f != nil {
			limit = max(limit, len(f.Items))
		}
		if len(a.Items) > limit {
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
