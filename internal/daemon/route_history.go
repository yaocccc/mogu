package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// The grant belongs to the displayed native owner, never a selected route.
func (h *handle) wholePiRoute(key driver.NativeKey) bool {
	return key.Kind == "pi" && h.logicalOnly && h.coldMember.Key == key &&
		h.availability == "available" && !h.piHistoryGap && !h.routes.transition.Load()
}

func (h *handle) routePreparation(key driver.NativeKey) session.SnapshotPreparation {
	if h.wholePiRoute(key) {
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
	}
	return p, err
}

// A separate metadata process may still see the version before the writer's
// HistoryStable event. Retry the same bounded read, never an unbounded tail.
func readStableSpan(ctx context.Context, d driver.Driver, key driver.NativeKey, span driver.Span) (session.ProjectedSpan, error) {
	prep := session.TimelinePreparation()
	data, err := readRouteSpan(ctx, d, key, span, prep)
	if key.Kind != "codex" || !errors.Is(err, driver.ErrHistory) {
		return data, err
	}
	select {
	case <-ctx.Done():
		return session.ProjectedSpan{}, ctx.Err()
	case <-time.After(100 * time.Millisecond):
		return readRouteSpan(ctx, d, key, span, prep)
	}
}

// Native start (or a skipped frame during a run) invalidates the estimate.
// Neither settlement nor idle authenticates the resulting branch. Keep the
// prefix for verification, but fence out reads queued before this event.
func (h *handle) observePiRouteHistory(ev driver.Event) {
	r := &h.routes
	if ev.Source.Key.Kind != "pi" || ev.Source.Key != h.coldMember.Key {
		return
	}
	if ev.Kind == driver.TurnDiagnostic && !r.unkeyedStarted && len(r.turns[""]) == 0 {
		return
	}
	h.piRoutePending = ev.Seq
	h.routeContext = h.routeContext.WithoutRecorded()
	r.readNext = ""
}

// A turn ACK may arrive before persistence. Never manufacture a transcript
// row from an input or an ACK: show the bounded native range only if it can be
// read back. An explicit history-stable notification may retry a missed read.
func (h *handle) readRouteThrough(through string) {
	if h.routes.transition.Load() {
		return
	}
	w := h.routes.writer
	if through == "" || w == nil || through == h.routes.tail {
		return
	}
	if h.routes.reading {
		h.routes.readNext = through
		return
	}
	key := w.Source().Key
	// A failed or pending append must hide the estimate, not discard
	// the verified prefix needed by a later HistoryStable notification.
	prefix := h.routeContext.WithoutRecorded()
	h.routeContext = prefix
	prep := h.routePreparation(key)
	i, ok := h.s.backends.Lookup(h.coldMember.Instance)
	if !ok || i.Driver == nil {
		return
	}
	after, pending := h.routes.tail, h.piRoutePending
	h.routes.reading = true
	h.goWithTimeout(h.s.ctx, 5*time.Second, func(ctx context.Context) {
		span := driver.Span{After: after, Through: through}
		var data session.ProjectedSpan
		var e error
		if key.Kind == "pi" {
			data, e = readRouteSpan(ctx, i.Driver, key, span, prep)
		} else {
			data, e = readStableSpan(ctx, i.Driver, key, span)
		}
		_, rich := i.Driver.(projectedReader)
		h.post(func() {
			h.routes.reading = false
			current := h.piRoutePending == pending
			if current && h.routes.writer == w && h.routes.releasing != w && !h.routes.transition.Load() &&
				h.routes.epoch == w.Source().Epoch && h.routes.tail == after && e == nil && data.History.Through == through {
				records := data.History.Records
				publicTip := len(records) > 0 && records[len(records)-1].ID == through
				// Pi can persist an extension or checkpoint after the reply.
				// Only advance the display cursor on the same verified owner;
				// never synthesize a public record or ACK from that cursor.
				if publicTip || h.routeContext == prefix && h.coldMember.Instance == i.ID &&
					h.wholePiRoute(key) && prep.VerifiedNonMessageLeaf(key, data) {
					h.applyRouteHistory(data, rich)
				}
			}
			next := h.routes.readNext
			h.routes.readNext = ""
			if next != "" && (!current || next != through) {
				h.readRouteThrough(next)
			}
		})
	})
}

// Compare complete ordered display blocks, not plaintext history or a single
// repeated prompt. Never infer a native cursor or an operation from a match.
func livePrefix(f *driver.LiveFrame, data session.ProjectedSpan) bool {
	if f == nil || data.MessageCount == 0 || data.MessageCount > f.MessageCount || len(data.Items) == 0 || len(data.Items) > len(f.Items) {
		return false
	}
	for i, item := range data.Items {
		v := f.Items[i]
		if item.MessageIndex <= 0 || item.MessageIndex > data.MessageCount || item.Text != v.Text || item.Thinking != v.Thinking {
			return false
		}
		v.ID, v.Running = item.ID, item.Running
		if !sameNonText(&v, &item) {
			return false
		}
	}
	for _, v := range f.Items[len(data.Items):] {
		if v.MessageIndex > 0 && v.MessageIndex <= data.MessageCount {
			return false
		}
	}
	return true
}

// Reserve native IDs before adopting any aliases. An alias granted on an
// earlier append may have to yield to a newly observed native cursor.
func (l *routeLive) reserveNative(prefix, native []session.Item) {
	for _, item := range native {
		id := item.ID
		if original := l.ids[id].native; original != "" {
			for i := range prefix {
				if prefix[i].ID == id {
					prefix[i].ID = original
					break
				}
			}
		}
		l.ids[id] = liveBlock{tool: item.ToolID}
	}
}

func (h *handle) reconcileLive(data session.ProjectedSpan, items []session.Item, native map[string]bool) {
	r := &h.routes
	l := r.stream.live
	if data.MessageCount == 0 {
		return
	}
	frame := r.live.frame
	if !l.shown {
		frame = joinLive(l.prior, l.frame)
	}
	if frame == nil {
		return
	}
	count := data.MessageCount
	if livePrefix(frame, data) {
		// Keep published reply identities only. User cursors can be sent
		// to fork verbatim and tool IDs are owned by the driver.
		for i, item := range items {
			if r.live.frame == nil || i >= len(r.live.frame.Items) {
				break
			}
			id := r.live.frame.Items[i].ID
			if item.Role == "assistant" && item.ToolID == "" && id != "" && !native[id] {
				l.ids[id] = liveBlock{native: item.ID}
				items[i].ID = id
			}
		}
	} else if l.prior != nil && l.priorThrough != "" && data.History.Through == l.priorThrough && count >= l.prior.MessageCount {
		count = l.prior.MessageCount
	} else if r.stream.through == data.History.Through && r.stream.through != "" && count >= frame.MessageCount {
		// A terminal read can include corrections or additional blocks.
		count = frame.MessageCount
	} else {
		// Unrelated history may still have claimed an active display ID.
		count = 0
	}
	if l.prior != nil {
		n := min(count, l.prior.MessageCount)
		l.prior = liveSuffix(l.prior, n)
		count -= n
	}
	l.confirmed += count
	l.frame = liveSuffix(l.frame, count)
	if l.shown {
		r.live.frame = joinLive(l.prior, l.scopedFrame())
	} else {
		r.live.frame = l.prior
	}
}

func (h *handle) applyRouteHistory(data session.ProjectedSpan, rich bool) {
	n := h.routes.stableN
	if n > len(h.state.Items) || h.routes.stream.live != nil && data.History.Through != "" && data.History.Through == h.routes.tail {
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
	if l := h.routes.stream.live; rich && l != nil {
		l.reserveNative(items[:n], items[n:])
		h.reconcileLive(data, items[n:], confirmed)
	}
	h.routes.stableN = len(items)
	if !rich && h.routes.live.frame == nil {
		for _, item := range h.state.Items[n:] {
			if !confirmed[item.ID] {
				items = append(items, item)
			}
		}
	}
	h.routes.tail = data.History.Through
	if h.wholePiRoute(h.coldMember.Key) {
		h.routeContext = data.RouteContext
		if h.routeContext != nil {
			h.piRoutePending = 0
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
