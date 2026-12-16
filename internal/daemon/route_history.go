package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// The grant belongs to the displayed native owner, never a selected route,
// transfer, or a segment which happens to start at the root.
func (h *handle) wholePiRoute(key driver.NativeKey) bool {
	return key.Kind == "pi" && h.logicalOnly && h.usesController() && !h.segmented() &&
		h.coldMember.Key == key && h.availability == "available" && !h.routes.historyGap && !h.piHistoryGap &&
		!h.routes.transition.Load() && h.routes.displaySegment == ""
}

func (h *handle) routePreparation(key driver.NativeKey) session.SnapshotPreparation {
	if h.wholePiRoute(key) {
		return session.WholeRoutePreparation(key, h.routeContext)
	}
	return session.TimelinePreparation()
}

// Prefer a driver's display projection; Record.Text is a disclosure-safe subset,
// not a transcript (it deliberately excludes tool output, reasoning and images).
func readRouteSpan(ctx context.Context, d driver.Driver, key driver.NativeKey, span driver.Span, prep session.SnapshotPreparation) (session.ProjectedSpan, error) {
	if _, ok := d.(projectedReader); ok {
		rows, err := projectNative(ctx, d, key, []driver.Span{span}, prep)
		if err != nil {
			return session.ProjectedSpan{}, err
		}
		return rows[0], rows[0].Err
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

// A turn ACK may arrive before persistence. Never manufacture a transcript
// row from an input or an ACK: show the bounded native range only if it can be
// read back. An explicit history-stable notification may retry a missed read.
// This path is only for one native member; sealed prefixes belong to P4.
func (h *handle) readRouteThrough(through string) {
	if h.routes.transition.Load() {
		return
	}
	if h.segmented() {
		h.reloadTransferTimeline()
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
	h.routeContext = h.routeContext.WithoutRecorded()
	prep := h.routePreparation(key)
	i, ok := h.s.backends.Lookup(h.coldMember.Instance)
	if !ok || i.Driver == nil {
		return
	}
	after := h.routes.tail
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
			if !h.segmented() && h.routes.writer == w && h.routes.tail == after && e == nil && data.History.Through == through && len(data.History.Records) > 0 && data.History.Records[len(data.History.Records)-1].ID == through {
				h.applyRouteHistory(data, rich)
			}
			next := h.routes.readNext
			h.routes.readNext = ""
			if next != "" && next != through {
				h.readRouteThrough(next)
			}
		})
	})
}
func (h *handle) applyRouteHistory(data session.ProjectedSpan, rich bool) {
	n := h.routes.stableN
	if n > len(h.state.Items) {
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
	h.routes.stableN = len(items)
	if !rich {
		for _, item := range h.state.Items[n:] {
			if !confirmed[item.ID] {
				items = append(items, item)
			}
		}
	}
	h.routes.tail = data.History.Through
	if h.wholePiRoute(h.coldMember.Key) {
		h.routeContext = data.RouteContext
	}
	h.state.Items = items
	h.state.MessageCount += data.MessageCount
	if rich {
		h.replayDisplay()
	}
	h.publish()
}
