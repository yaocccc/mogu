package daemon

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// The budget bounds the JSON items array, not session metadata or the envelope.
const (
	defaultHistoryBytes   = 64 << 10
	maxHistoryBytes       = 256 << 10
	minHistoryBytes       = 1 << 10
	maxHistoryItems       = 100
	maxOlderItems         = 256 // explicit history reads only, never live patches
	itemChunkBytes        = 32 << 10
	maxDeferredHydrations = 2  // daemon-wide concurrent large-item hydrations
	maxDeferredWaiters    = 32 // per-flight coalesced waiter bound
)

type deferredFlightKey struct {
	rev         uint64
	index       int
	toolDisplay bool
}

type deferredWaiter struct {
	p          *peer
	w          *transcriptWindow
	reqID      uint64
	opts       proto.SessionItemChunkParams
	stopCancel func() bool
}

// Actor-owned singleflight state for one in-flight deferred item hydration.
// Only the handle goroutine reads or mutates waiters, finished, or deferredFlights.
type deferredFlight struct {
	key      deferredFlightKey
	itemID   string
	cancel   context.CancelFunc
	waiters  []deferredWaiter
	finished bool
}

// Owned by the handle goroutine. Keep at most one explicitly requested item
// encoding per window reader, released on completion, revision change or detach.
type transcriptWindow struct {
	budget          int
	lazyToolDetails bool
	toolDisplay     bool
	// A nonzero end identifies the complete tail last sent in a snapshot or replacement.
	fullTailEnd int
	fullTailID  string
	// Individually fitting tools deferred to fit a multi-item replacement.
	compactTools map[int]bool
	chunkIndex   int
	chunk        []byte
}

func (w *transcriptWindow) rememberTail(start int, items []view.Item) {
	for index := range w.compactTools {
		if index >= start {
			delete(w.compactTools, index)
		}
	}
	for i, item := range items {
		if item.Running && item.DeferredBytes > 0 && item.DeferredBytes+2 <= w.budget {
			maputil.Put(&w.compactTools, start+i, true)
		}
	}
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

// Strip before clipping: a cut through an OSC title or link could expose
// control payload as visible text. The byte-oriented ANSI parser does not
// recognize Unicode C1 introducers; leave those items for the full renderer.
func previewSource(text string) string {
	if strings.IndexByte(text, 0xc2) >= 0 && strings.ContainsAny(text, "\u0090\u0098\u009b\u009d\u009e\u009f") {
		return ""
	}
	if strings.ContainsRune(text, '\x1b') {
		return ansi.Strip(text)
	}
	return text
}

// A busy transcript may change revision faster than a reader can hydrate a
// marker. Spend spare bytes on the latest visible text, never at the cost of
// another row. The marker still addresses the exact original, not this preview.
func (h *handle) previewDeferred(start int, items []view.Item, room int) {
	const limit = 1024 - len("…")
	for i := len(items) - 1; i >= 0 && room > 0; i-- {
		v := &items[i]
		if v.DeferredBytes == 0 || v.Display != nil {
			continue
		}
		var text string
		switch v.Role {
		case "user":
			text = previewPrefix(previewSource(h.snapshot.Items[start+i].Text), limit)
		case "assistant", "tool", "toolResult":
			text = previewSource(h.snapshot.Items[start+i].Text)
			if len(text) > limit {
				j := len(text) - limit
				for j < len(text) && !utf8.RuneStart(text[j]) {
					j++
				}
				text = "…" + text[j:]
			}
		default:
			continue
		}
		if n := len(`,"text":`) + len(marshal(text)); text != "" && n <= room {
			v.Text = text
			room -= n
		}
	}
}

func (h *handle) historySlice(before, budget, limit int, w *transcriptWindow) proto.SessionHistoryPage {
	page := proto.SessionHistoryPage{Revision: h.snapshot.Revision, ItemBase: before, Items: []view.Item{}}
	used := 1 // JSON closing bracket; each item pays for '[' or a comma.
	for page.ItemBase > 0 && len(page.Items) < limit {
		i := page.ItemBase - 1
		item, n := h.windowItem(i, budget, w)
		if used+1+n > budget {
			break
		}
		used += 1 + n
		page.Items = append(page.Items, item)
		page.ItemBase = i
	}
	slices.Reverse(page.Items)
	h.previewDeferred(page.ItemBase, page.Items, budget-used)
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
	if p.ctx.Err() != nil {
		p.reply(reqID, nil, logicalUnavailable("session_closed"))
		return
	}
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

	key := deferredFlightKey{rev: rev, index: opts.Index, toolDisplay: w.toolDisplay}
	if flight, ok := h.deferredFlights[key]; ok && !flight.finished {
		if len(flight.waiters) >= maxDeferredWaiters {
			p.reply(reqID, nil, problem(proto.CodeBusy, "item hydration busy"))
			return
		}
		h.attachDeferredWaiter(flight, p, w, reqID, opts)
		return
	}

	var slots chan struct{}
	if h.s != nil {
		slots = h.s.deferredSlots
	}
	if slots != nil {
		select {
		case slots <- struct{}{}:
		default:
			p.reply(reqID, nil, problem(proto.CodeBusy, "item hydration busy"))
			return
		}
	}

	parentCtx := context.Background()
	if h.s != nil && h.s.ctx != nil {
		parentCtx = h.s.ctx
	}
	loadCtx, cancel := context.WithCancel(parentCtx)
	flight := &deferredFlight{
		key:    key,
		itemID: base.ID,
		cancel: cancel,
	}
	if h.deferredFlights == nil {
		h.deferredFlights = make(map[deferredFlightKey]*deferredFlight)
	}
	h.deferredFlights[key] = flight
	h.attachDeferredWaiter(flight, p, w, reqID, opts)

	h.ops.Go(func() {
		defer cancel()
		release := func() {
			if slots != nil {
				<-slots
			}
		}
		hydrated, err := def.Load(loadCtx, base)
		var chunk []byte
		if err == nil {
			chunk, err = json.Marshal(hydrated)
			if err == nil && len(chunk) != expectedBytes {
				err = problem(proto.CodeUnavailable, "item payload changed")
			}
		}
		// Count the encoded payload until the actor accepts it or shuts down.
		if !h.post(func() {
			release()
			h.finishDeferredFlight(flight, chunk, err)
		}) {
			release()
		}
	})
}

func (h *handle) attachDeferredWaiter(flight *deferredFlight, p *peer, w *transcriptWindow, reqID uint64, opts proto.SessionItemChunkParams) {
	wt := deferredWaiter{p: p, w: w, reqID: reqID, opts: opts}
	wt.stopCancel = context.AfterFunc(p.ctx, func() {
		h.post(func() {
			h.cancelDeferredWaiter(flight, p, reqID)
		})
	})
	flight.waiters = append(flight.waiters, wt)
}

func (h *handle) finishDeferredFlight(flight *deferredFlight, chunk []byte, err error) {
	if flight.finished {
		return
	}
	flight.finished = true
	if h.deferredFlights[flight.key] == flight {
		delete(h.deferredFlights, flight.key)
	}
	waiters := flight.waiters
	flight.waiters = nil
	for _, wt := range waiters {
		if wt.stopCancel != nil {
			wt.stopCancel()
		}
		switch {
		case h.retired || h.subs[wt.p] != wt.w:
			wt.p.reply(wt.reqID, nil, logicalUnavailable("session_closed"))
		case h.snapshot.Revision != flight.key.rev || wt.opts.Index >= len(h.snapshot.Items) || h.snapshot.Items[wt.opts.Index].ID != flight.itemID:
			wt.p.reply(wt.reqID, nil, problem(proto.CodeConflict, "transcript revision changed"))
		case err != nil:
			wt.p.reply(wt.reqID, nil, problem(proto.CodeUnavailable, "item payload unavailable"))
		default:
			wt.w.chunk, wt.w.chunkIndex = chunk, wt.opts.Index
			res, rerr := h.serveItemChunk(wt.w, wt.opts)
			wt.p.reply(wt.reqID, res, rerr)
		}
	}
}

func (h *handle) abortDeferredFlight(flight *deferredFlight, replyErr error) {
	if flight.finished {
		return
	}
	flight.finished = true
	if h.deferredFlights[flight.key] == flight {
		delete(h.deferredFlights, flight.key)
	}
	waiters := flight.waiters
	flight.waiters = nil
	flight.cancel()
	for _, wt := range waiters {
		if wt.stopCancel != nil {
			wt.stopCancel()
		}
		wt.p.reply(wt.reqID, nil, replyErr)
	}
}

func (h *handle) cancelDeferredWaiter(flight *deferredFlight, p *peer, reqID uint64) {
	if flight.finished {
		return
	}
	idx := slices.IndexFunc(flight.waiters, func(wt deferredWaiter) bool {
		return wt.p == p && wt.reqID == reqID
	})
	if idx < 0 {
		return
	}
	wt := flight.waiters[idx]
	flight.waiters = slices.Delete(flight.waiters, idx, idx+1)
	if wt.stopCancel != nil {
		wt.stopCancel()
	}
	wt.p.reply(wt.reqID, nil, logicalUnavailable("session_closed"))
	if len(flight.waiters) == 0 {
		flight.finished = true
		if h.deferredFlights[flight.key] == flight {
			delete(h.deferredFlights, flight.key)
		}
		flight.cancel()
	}
}

func (h *handle) cancelPeerDeferred(p *peer) {
	for _, flight := range h.deferredFlights {
		if flight.finished {
			continue
		}
		kept := flight.waiters[:0]
		for _, wt := range flight.waiters {
			if wt.p == p {
				if wt.stopCancel != nil {
					wt.stopCancel()
				}
				wt.p.reply(wt.reqID, nil, logicalUnavailable("session_closed"))
			} else {
				kept = append(kept, wt)
			}
		}
		clear(flight.waiters[len(kept):])
		flight.waiters = kept
		if len(flight.waiters) == 0 {
			flight.finished = true
			delete(h.deferredFlights, flight.key)
			flight.cancel()
		}
	}
}

func (h *handle) cancelStaleDeferred(rev uint64) {
	for _, flight := range h.deferredFlights {
		if flight.key.rev != rev {
			h.abortDeferredFlight(flight, problem(proto.CodeConflict, "transcript revision changed"))
		}
	}
}

func (h *handle) cancelAllDeferred() {
	for _, flight := range h.deferredFlights {
		h.abortDeferredFlight(flight, logicalUnavailable("session_closed"))
	}
	clear(h.deferredFlights)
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
	h.cancelStaleDeferred(h.snapshot.Revision)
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
		if fits && !summary && !isDeferred && !w.compactTools[d.Index] && len(d.Text)+len(d.Thinking) <= budget {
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
		replace := func(i int, item view.Item) {
			if p.Items == a {
				p.Items = &proto.ItemsPatch{Start: a.Start, Items: slices.Clone(a.Items)}
			}
			p.Items.Items[i] = item
		}
		scan := 0
		for i := range a.Items {
			item, n := h.windowItem(a.Start+i, budget, w)
			if item.Display != nil || item.ToolSummary || item.DeferredBytes > 0 {
				replace(i, item)
			}
			used += n
			if i > 0 {
				used++
			}
			// Parallel running tools can each fit while their replacement
			// suffix does not. Defer the older tool payloads before resetting
			// a lazy reader and losing its already loaded conversation.
			for used > budget && w.lazyToolDetails && scan <= i {
				j := scan
				scan++
				v := p.Items.Items[j]
				if !v.Running || v.DeferredBytes != 0 || (v.Role != "tool" && v.Role != "toolResult") {
					continue
				}
				full := len(marshal(v))
				marker := deferredItem(v, full, budget)
				if saved := full - len(marshal(marker)); saved > 0 {
					replace(j, marker)
					used -= saved
				}
			}
			if used > budget {
				return false
			}
		}
		if p.Items != a {
			h.previewDeferred(a.Start, p.Items.Items, budget-used)
		}
	}
	return true
}
