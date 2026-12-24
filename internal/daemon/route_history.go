package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

type historyPhase uint8

const (
	historyIdle     historyPhase = iota
	historyDeferred              // a private draft can queue a cursor without starting a read
	historyReading
	historyReadingAgain
)

type historyRead struct {
	phase  historyPhase
	next   string // latest queued cursor, only in deferred or readingAgain
	tailOp string // deferred unbounded tail refresh op when no cursor is queued
}

// routeHistory owns verified history cursors, stable item ID caches and
// authenticated fork boundaries for one session actor.
type routeHistory struct {
	tail         string
	stableN      int
	stableIDBase *session.Item
	stableIDLen  int
	stableIDs    map[string]struct{}
	forkEntries  map[string]string // stable user item -> authenticated native cursor
	forkPrefix   driver.Span
	history      historyRead
}

func (r historyRead) active() bool {
	return r.phase == historyReading || r.phase == historyReadingAgain
}

func (r *historyRead) start() {
	if r.phase == historyDeferred {
		r.phase = historyReadingAgain
	} else {
		r.phase = historyReading
	}
}

func (r *historyRead) finish() {
	if r.phase == historyReadingAgain {
		r.phase = historyDeferred
	} else {
		r.phase = historyIdle
	}
}

func (r *historyRead) queue(through string) {
	if r.active() {
		r.phase = historyReadingAgain
	} else {
		r.phase = historyDeferred
	}
	r.next = through
	r.tailOp = ""
}

func (r *historyRead) queueTail(op string) {
	if r.next == "" {
		r.tailOp = op
	}
}

// Losing the cursor's authority doesn't retire the outstanding callback.
func (r *historyRead) cancelNext() {
	switch r.phase {
	case historyReadingAgain:
		r.phase = historyReading
	case historyDeferred:
		r.phase = historyIdle
	}
	r.next = ""
	r.tailOp = ""
}

func (r *historyRead) takeNext() string {
	next := r.next
	r.cancelNext()
	return next
}

func (r *historyRead) takeTail() string {
	op := r.tailOp
	r.tailOp = ""
	return op
}

// Install a verified branch before the actor's first publication.
func (h *handle) installRouteHistory(span session.ProjectedSpan) {
	h.state.Items = span.Items
	h.state.Name, h.state.Model, h.state.Thinking = span.Name, span.Model, span.Thinking
	h.routes.stableN = len(span.Items)
	h.routes.recordForkCursors(span)
	h.routes.tail = span.History.Through
	h.routeContext = span.RouteContext
	h.state.Stats = span.Stats
	h.state.MessageCount = span.MessageCount
}

// The grant belongs to the displayed native owner, never a selected route.
func (h *handle) wholeRecordedRoute(key driver.NativeKey) bool {
	return backend.ProjectionFor(key.Kind).RecordedContext && h.nativeRef.Key == key &&
		h.availability == "available" && !h.routes.mutating()
}

func (h *handle) routePreparation(key driver.NativeKey) session.SnapshotPreparation {
	if h.wholeRecordedRoute(key) {
		return session.WholeRoutePreparation(key, h.routeContext)
	}
	return session.TimelinePreparation()
}

type projectedReader interface {
	ReadProjectedSpans(context.Context, driver.NativeKey, []driver.Span, session.SnapshotPreparation) ([]session.ProjectedSpan, error)
}

// Prefer a driver's display projection; Record.Text is a disclosure-safe subset,
// not a transcript (it deliberately excludes tool output, reasoning and images).
func readRouteSpan(ctx context.Context, d driver.Driver, key driver.NativeKey, span driver.Span, prep session.SnapshotPreparation) (session.ProjectedSpan, error) {
	if r, ok := d.(projectedReader); ok {
		rows, err := r.ReadProjectedSpans(ctx, key, []driver.Span{span}, prep)
		if err != nil {
			return session.ProjectedSpan{}, err
		}
		if len(rows) != 1 {
			return session.ProjectedSpan{}, driver.ErrHistory
		}
		row := rows[0]
		if row.Err != nil || len(row.ItemEntries) != len(row.Items) || row.History.Fingerprint == "" ||
			span.Through != "" && row.History.Through != span.Through || span.Fingerprint != "" && row.History.Fingerprint != span.Fingerprint {
			return session.ProjectedSpan{}, driver.ErrHistory
		}
		row.RouteContext = row.RoutePrefix()
		return row, nil
	}
	hist, err := d.ReadHistory(ctx, key, span)
	p := session.ProjectedSpan{History: hist, MessageCount: len(hist.Records)}
	for n, r := range hist.Records {
		p.Items = append(p.Items, session.Item{ID: r.ID, Role: r.Role, Text: r.Text, MessageIndex: n + 1})
		p.ItemEntries = append(p.ItemEntries, r.ID)
	}
	return p, err
}

// A separate metadata process may still see the version before the writer's
// HistoryStable event. Retry the same bounded read, never an unbounded tail.
func readPreparedStableSpan(ctx context.Context, d driver.Driver, key driver.NativeKey, span driver.Span, prep session.SnapshotPreparation) (session.ProjectedSpan, error) {
	data, err := readRouteSpan(ctx, d, key, span, prep)
	retryable := errors.Is(err, driver.ErrHistory) ||
		(err == nil && span.Through == "" && data.History.Through == span.After)
	if !retryable || !backend.ProjectionFor(key.Kind).EventualHistory {
		return data, err
	}
	select {
	case <-ctx.Done():
		return session.ProjectedSpan{}, ctx.Err()
	case <-time.After(100 * time.Millisecond):
		return readRouteSpan(ctx, d, key, span, prep)
	}
}

// A native start, a skipped frame during a run, or either compaction edge
// invalidates the estimate. Compaction can occur outside a run.
// Neither settlement nor idle authenticates the resulting branch. Keep the
// prefix for verification, but fence out reads queued before this event.
func (h *handle) observeRouteHistory(ev driver.Event) {
	r := &h.routes
	if ev.Source.Key != h.nativeRef.Key || !backend.ProjectionFor(ev.Source.Key.Kind).RecordedContext {
		return
	}
	if ev.Kind == driver.TurnDiagnostic && !r.unkeyedStarted && len(r.turns) == 0 {
		return
	}
	h.pendingHistorySeq = ev.Seq
	h.routeContext = h.routeContext.WithoutRecorded()
	r.history.cancelNext()
}

// A turn ACK may arrive before persistence. Never manufacture a transcript
// row from an input or an ACK: show the bounded native range only if it can be
// read back. An explicit history-stable notification may retry a missed read.
func (h *handle) readRouteThrough(through string) {
	if through == "" {
		return
	}
	h.readRouteHistory(through, "")
}

// readRouteTail refreshes persisted history asynchronously after a
// RequestRunner turn settles without blocking settlement on storage I/O.
func (h *handle) readRouteTail(op string) {
	h.readRouteHistory("", op)
}

func (h *handle) readRouteHistory(through, tailOp string) {
	if h.routes.mutating() {
		return
	}
	w := h.routes.writer
	if w == nil || (through != "" && through == h.routes.tail) {
		return
	}
	key := w.Source().Key
	// A private draft cannot prepare a whole branch yet. Advancing its
	// timeline now would consume the cursor without verifying the context.
	if h.routes.history.active() || h.creation != nil && h.creation.key == key && backend.ProjectionFor(key.Kind).RecordedContext {
		if through != "" {
			h.routes.history.queue(through)
		} else {
			h.routes.history.queueTail(tailOp)
		}
		return
	}
	if through == "" && (h.routes.inFlight() || len(h.routes.turns) > 0) {
		h.routes.history.queueTail(tailOp)
		return
	}
	// A failed or pending append must hide the estimate, not discard
	// the verified prefix needed by a later HistoryStable notification.
	prefix := h.routeContext.WithoutRecorded()
	h.routeContext = prefix
	prep := h.routePreparation(key)
	i, ok := h.s.backends.Lookup(h.nativeRef.Instance)
	if !ok || i.Driver == nil {
		return
	}
	after, pending := h.routes.tail, h.pendingHistorySeq
	h.routes.history.start()
	h.goWithTimeout(h.s.ctx, 5*time.Second, func(ctx context.Context) {
		span := driver.Span{After: after, Through: through}
		data, e := readPreparedStableSpan(ctx, i.Driver, key, span, prep)
		_, rich := i.Driver.(projectedReader)
		h.post(func() {
			h.routes.history.finish()
			current := h.pendingHistorySeq == pending
			sameOwner := current && h.routes.writer == w && !h.routes.releasing(w) && !h.routes.mutating() &&
				h.routes.epoch == w.Source().Epoch && h.routes.tail == after
			if through != "" {
				if sameOwner && e == nil && data.History.Through == through {
					records := data.History.Records
					publicTip := len(records) > 0 && records[len(records)-1].ID == through
					// An extension or checkpoint can follow the reply.
					// Only advance the display cursor on the same verified owner;
					// never synthesize a public record or ACK from that cursor.
					if publicTip || h.routeContext == prefix && h.nativeRef.Instance == i.ID &&
						h.wholeRecordedRoute(key) && prep.VerifiedNonMessageLeaf(key, data) {
						h.applyRouteHistory(data, rich)
					}
				}
			} else if sameOwner {
				if h.routes.inFlight() || len(h.routes.turns) > 0 {
					h.routes.history.queueTail(tailOp)
				} else if e == nil && data.History.Through != "" && data.History.Through != after {
					if tailOp != "" {
						h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.HistoryStable, OperationID: tailOp, ItemID: data.History.Through})
					}
					h.applyRouteHistory(data, rich)
				}
			}
			if next := h.routes.history.takeNext(); next != "" && (!current || next != through) {
				h.readRouteThrough(next)
			} else if nextTail := h.routes.history.takeTail(); nextTail != "" && !h.routes.inFlight() && len(h.routes.turns) == 0 {
				h.readRouteTail(nextTail)
			}
		})
	})
}

// Compare complete ordered blocks in the retained window. Eviction leaves
// an absolute ordinal gap, not a new origin for the next history read.
func (l *routeLive) livePrefix(data session.ProjectedSpan, stable int) (int, bool) {
	f := l.frame
	if data.MessageCount > f.MessageCount {
		return 0, false
	}
	gap := max(0, l.parts[0].base-stable)
	for _, v := range f.Items {
		if v.MessageIndex > 0 {
			gap = max(gap, v.MessageIndex-1)
			break
		}
	}
	first := 0
	for first < len(data.Items) && data.Items[first].MessageIndex > 0 && data.Items[first].MessageIndex <= gap {
		first++
	}
	n := len(data.Items) - first
	if n == 0 {
		return first, data.MessageCount <= gap
	}
	if n > len(f.Items) {
		return 0, false
	}
	for i, item := range data.Items[first:] {
		if item.MessageIndex <= 0 || item.MessageIndex > data.MessageCount || !sameLiveBlock(f.Items[i], item) {
			return 0, false
		}
	}
	for _, v := range f.Items[n:] {
		if v.MessageIndex > 0 && v.MessageIndex <= data.MessageCount {
			return 0, false
		}
	}
	return first, true
}

func sameLiveBlock(v, item session.Item) bool {
	v.ID, v.Running = item.ID, item.Running
	return v.Text == item.Text && v.Thinking == item.Thinking && sameNonText(&v, &item)
}

// A retry can leave failed previews between the user and the final reply.
// At its verified leaf, require the entire last fragment to match the history
// suffix before discounting those previews. A user alone is not evidence.
func retryReplyCovered(data session.ProjectedSpan, part []session.Item, end int) bool {
	first := len(data.Items) - len(part)
	if first < 0 || len(part) == 0 {
		return false
	}
	last := part[len(part)-1]
	if last.Role != "assistant" || last.MessageIndex != end {
		return false
	}
	for i, v := range part {
		v.MessageIndex -= end - data.MessageCount
		if v.MessageIndex <= 0 || !sameLiveBlock(v, data.Items[first+i]) {
			return false
		}
	}
	return true
}

// Reserve native IDs before adopting aliases. An earlier alias must yield
// even when the colliding native cursor arrives in a later read.
func (l *routeLive) reserveNative(prefix, native []session.Item) {
	for _, item := range native {
		id := item.ID
		if original := l.native[id]; original != "" {
			for i := range prefix {
				if prefix[i].ID == id {
					prefix[i].ID = original
					break
				}
			}
		}
		l.native[id] = ""
		if item.ToolID != "" {
			l.tools[item.ToolID] = true
		}
	}
}

// A matching settled leaf covers through that execution, including transient
// retry fragments, but never a later run. An interrupted reply may have only
// persisted its user message; leave the stopped remainder on display.
func (l *routeLive) reconcile(data session.ProjectedSpan, stable int, items []session.Item) {
	if data.MessageCount == 0 {
		return
	}
	if l.frame == nil {
		// A read can finish between the start and its first frame. It
		// precedes this frame; it has not confirmed any of its messages.
		if len(l.parts) != 0 {
			l.current().base += data.MessageCount
		}
		return
	}
	f := l.frame
	count := 0
	if first, match := l.livePrefix(data, stable); match {
		count = data.MessageCount
		// Only published, completely matched replies may retain an alias.
		// Fork cursors and tool identities always belong to history.
		for i := first; i < len(items); i++ {
			item := &items[i]
			id := f.Items[i-first].ID
			if _, reserved := l.native[id]; !reserved && item.Role == "assistant" && item.ToolID == "" && id != "" {
				l.native[id] = item.ID
				item.ID = id
			}
		}
	}
	start := 0
	for i, p := range l.parts {
		if p.through == "" || p.through != data.History.Through {
			start += p.rows
			continue
		}
		end := f.MessageCount
		if i+1 < len(l.parts) {
			end = max(0, l.parts[i+1].base-stable)
		}
		retry := i > 0 && l.parts[i-1].through == ""
		if !p.interrupted || data.MessageCount >= end ||
			count == 0 && retry && retryReplyCovered(data, f.Items[start:start+p.rows], end) {
			count = end
		}
		break
	}
	// Rebase the remaining absolute ranges when a terminal correction was
	// shorter/longer than the preview, or unrelated history was inserted.
	out := &driver.LiveFrame{MessageCount: f.MessageCount - count}
	clear(l.ids)
	rows := f.Items
	for i := range l.parts {
		p := &l.parts[i]
		p.base += data.MessageCount - count
		part := rows[:p.rows]
		rows = rows[p.rows:]
		p.rows, p.bytes = 0, len(p.title)+len(p.turn)
		for _, v := range part {
			l.appendItem(out, p, v, -count)
		}
		if p.rows == 0 {
			p.title, p.bytes = "", len(p.turn)
		}
	}
	l.limit(out)
}

func (h *handle) reconcileLive(data session.ProjectedSpan, prefix, items []session.Item) {
	r := &h.routes
	l := &r.live
	if pending := r.stream.live; pending != nil {
		l = &pending.routeLive
	}
	l.reserveNative(prefix, items)
	if l.shown {
		l.reconcile(data, h.state.MessageCount, items)
		r.live = *l
	} else {
		// The pending projection is not evidence that an ID was published.
		r.live.reconcile(data, h.state.MessageCount, items)
		l.reconcile(data, h.state.MessageCount, nil)
	}
}

func (h *handle) applyRouteHistory(data session.ProjectedSpan, rich bool) {
	n := h.routes.stableN
	live := h.routes.stream.live != nil || h.routes.live.native != nil
	if n > len(h.state.Items) || live && data.History.Through != "" && data.History.Through == h.routes.tail {
		return
	}
	items := make([]session.Item, 0, len(h.state.Items)+len(data.Items))
	items = append(items, h.state.Items[:n]...)
	confirmed := make(map[string]bool, len(data.Items))
	for _, v := range data.Items {
		if v.ID == "" || confirmed[v.ID] {
			return
		}
		confirmed[v.ID] = true
		if v.MessageIndex > 0 {
			v.MessageIndex += h.state.MessageCount
		}
		items = append(items, v)
	}
	if rich && live {
		h.reconcileLive(data, items[:n], items[n:])
	}
	h.routes.stableN = len(items)
	if !rich && h.routes.live.frame == nil {
		for _, item := range h.state.Items[n:] {
			if !confirmed[item.ID] {
				items = append(items, item)
			}
		}
	}
	h.routes.recordForkCursors(data)
	h.routes.tail = data.History.Through
	if h.wholeRecordedRoute(h.nativeRef.Key) {
		h.routeContext = data.RouteContext
		if h.routeContext != nil {
			h.pendingHistorySeq = 0
		}
	}
	h.state.Items = items
	h.state.MessageCount += data.MessageCount
	if h.routes.live.frame != nil {
		h.replaceLiveTail(false)
	} else if rich {
		h.replayDisplay()
	}
	h.publish()
}
