package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// Prefer a driver's display projection; Record.Text is a disclosure-safe subset,
// not a transcript (it deliberately excludes tool output, reasoning and images).
func readRouteSpan(ctx context.Context, d driver.Driver, key driver.NativeKey, span driver.Span) (session.ProjectedSpan, error) {
	if _, ok := d.(projectedReader); ok {
		rows, err := projectNative(ctx, d, key, []driver.Span{span})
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
	data, err := readRouteSpan(ctx, d, key, span)
	if key.Kind != "codex" || !errors.Is(err, driver.ErrHistory) {
		return data, err
	}
	select {
	case <-ctx.Done():
		return session.ProjectedSpan{}, ctx.Err()
	case <-time.After(100 * time.Millisecond):
		return readRouteSpan(ctx, d, key, span)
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
	i, ok := h.s.backends.Lookup(h.coldMember.Instance)
	if !ok || i.Driver == nil {
		return
	}
	key := w.Source().Key
	after := h.routes.tail
	h.routes.reading = true
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, 5*time.Second)
		defer cancel()
		data, e := readStableSpan(ctx, i.Driver, key, driver.Span{After: after, Through: through})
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
	h.state.Items = items
	h.state.MessageCount += data.MessageCount
	if rich {
		h.replayDisplay()
	}
	h.publish()
}
