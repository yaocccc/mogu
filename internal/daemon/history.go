package daemon

import (
	"encoding/json"
	"maps"
	"slices"
	"unicode/utf8"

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

func (s *sessionProjection) itemSize(index int) int {
	if n, ok := s.itemSizes[index]; ok {
		return n
	}
	n := len(marshal(s.snapshot.Items[index]))
	maputil.Put(&s.itemSizes, index, n)
	return n
}

// jsonStringContentLen returns len(json.Marshal(s)) - 2 without allocating,
// matching Go's encoding/json escaping rules (including HTML <, >, & and U+2028/U+2029).
func jsonStringContentLen(s string) int {
	n := 0
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			switch {
			case b == '\\' || b == '"' || b == '\b' || b == '\f' || b == '\n' || b == '\r' || b == '\t':
				n += 2
			case b < 0x20 || b == '<' || b == '>' || b == '&':
				n += 6
			default:
				n++
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || r == '\u2028' || r == '\u2029' {
			n += 6
		} else {
			n += size
		}
		i += size
	}
	return n
}

// If an append delta grows a cached item, account for just the new JSON
// string content (and the formerly omitted field), not the full transcript.
func addedStringBytes(field, current, delta string) int {
	if delta == "" {
		return 0
	}
	growth := jsonStringContentLen(delta)
	if len(current) == len(delta) {
		growth += len(field) + len(`,"":""`)
	}
	return growth
}

func (s *sessionProjection) advanceItemSizes(p proto.Patch, oldLen int, next []view.Item) {
	if len(s.itemSizes) == 0 {
		return
	}
	if a := p.Items; a != nil {
		// For sparse window caches, invalidate only the cached indices.
		if oldLen-a.Start < len(s.itemSizes) {
			for i := a.Start; i < oldLen; i++ {
				delete(s.itemSizes, i)
			}
		} else {
			maps.DeleteFunc(s.itemSizes, func(i, _ int) bool { return i >= a.Start })
		}
	}
	for _, d := range p.Deltas {
		if n, ok := s.itemSizes[d.Index]; ok {
			item := &next[d.Index]
			growth := addedStringBytes("text", item.Text, d.Text) + addedStringBytes("thinking", item.Thinking, d.Thinking)
			s.itemSizes[d.Index] = n + growth
		}
	}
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

// The full-size cache belongs to the original items, never their summaries.
func (h *handle) windowItem(index, budget int, w *transcriptWindow) (view.Item, int) {
	return h.windowItemCached(index, budget, w, nil)
}

func (h *handle) windowItemCached(index, budget int, w *transcriptWindow, displays map[int]*view.ToolDisplay) (view.Item, int) {
	item := h.snapshot.Items[index]
	if w.toolDisplay {
		item.Display = h.cachedToolDisplay(index, item, displays)
	}
	if w.lazyToolDetails && summarizeTool(item) {
		return toolSummary(item, budget)
	}
	n := h.itemSize(index) + toolDisplayBytes(item.Display)
	if n+2 > budget {
		item = deferredItem(item, n, budget)
		n = len(marshal(item))
	}
	return item, n
}

func (h *handle) cachedToolDisplay(index int, item view.Item, displays map[int]*view.ToolDisplay) *view.ToolDisplay {
	if h.displayViews == nil || item.ToolName == "" {
		return nil
	}
	if displays != nil {
		if d, ok := displays[index]; ok {
			return d
		}
		d := h.toolDisplay(item)
		displays[index] = d
		return d
	}
	return h.toolDisplay(item)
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
			item.Display = h.toolDisplay(item)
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

// Keep the metadata cache separate for peers observing someone else's draft.
type metaVisibility uint8

const (
	fullMeta metaVisibility = iota
	readOnlyDraft
	metaVariants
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
	var projected bool
	var withDisplay proto.Patch
	var displays map[int]*view.ToolDisplay
	for peer, w := range h.subs {
		p := patch
		display := w.toolDisplay && (refresh || h.displayViews != nil)
		if display {
			if !projected {
				if h.displayViews != nil {
					displays = make(map[int]*view.ToolDisplay)
				}
				withDisplay, projected = h.displayPatchCached(patch, refresh, displays), true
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
		w.chunk = nil
		key := windowKey{w.budget, w.fullTailEnd, w.fullTailID, w.lazyToolDetails, display, v}
		if result, ok := shared[key]; ok {
			w.fullTailEnd, w.fullTailID = result.tailEnd, result.tailID
			peer.send(result.msg)
			continue
		}
		if !h.prepareWindowPatchCached(&p, w, displays) {
			w.rememberTail(0, nil)
			p = proto.Patch{WindowReset: true, Session: p.Session, Revision: p.Revision}
			frame = &reset
		} else if p.Items != nil {
			w.rememberTail(p.Items.Start, p.Items.Items)
			if p.Items != patch.Items || display {
				frame = &outgoing{}
			}
		}
		if frame.data == nil {
			if p.Meta != nil && v != 0 {
				p.Meta = new(h.projectMeta(*p.Meta, v))
			}
			*frame = event(proto.EventSessionPatch, p)
		}
		if shared != nil {
			shared[key] = windowResult{*frame, w.fullTailEnd, w.fullTailID}
		}
		peer.send(*frame)
	}
}

// Deltas precede the replacement suffix in ascending order. If a client
// needs a marker or summary, send the current suffix from that index. This
// also covers a large running tool followed by other live items.
func (h *handle) prepareWindowPatch(p *proto.Patch, w *transcriptWindow) bool {
	return h.prepareWindowPatchCached(p, w, nil)
}

func (h *handle) prepareWindowPatchCached(p *proto.Patch, w *transcriptWindow, displays map[int]*view.ToolDisplay) bool {
	budget, used := w.budget, 2
	for i, d := range p.Deltas {
		completeTail := w.fullTailEnd == d.Index+1 && w.fullTailID == d.ID
		item := h.snapshot.Items[d.Index]
		summary := w.lazyToolDetails && summarizeTool(item)
		fits := completeTail
		if !fits && !summary {
			n := h.itemSize(d.Index)
			if w.toolDisplay {
				n += toolDisplayBytes(h.cachedToolDisplay(d.Index, item, displays))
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
		limit := max(maxHistoryItems, len(h.routes.stream.rows))
		if f := h.routes.live.frame; f != nil {
			limit = max(limit, len(f.Items))
		}
		if len(a.Items) > limit {
			return false
		}
		for i := range a.Items {
			item, n := h.windowItemCached(a.Start+i, budget, w, displays)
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
