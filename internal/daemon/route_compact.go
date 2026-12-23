package daemon

import (
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

type compactRequest struct {
	peer         *peer
	id           uint64
	instructions string
}

// Reserve the write slot across cold resume and the entire native operation.
// A session allows at most one active compaction; concurrent or incompatible
// requests fail busy immediately rather than entering a waiting queue.
func (h *handle) compactRoute(p *peer, request uint64, v proto.CompactParams) error {
	r := &h.routes
	caps := h.ownerCapabilities()
	if err := checkCompact(caps, v.Instructions); err != nil {
		return err
	}
	if h.compactBusy() {
		return driver.ErrBusy
	}
	m, err := h.nativeOwner(p, true)
	if err != nil {
		return err
	}
	c := &compactRequest{peer: p, id: request, instructions: v.Instructions}
	r.control = routeControl{phase: controlCompact, compact: c}
	if r.writer == nil {
		h.openRouteWriter(m, func(err error) {
			if err != nil {
				if errors.Is(err, driver.ErrBusy) {
					err = problem(proto.CodeReadOnly, "native writer unavailable")
				}
				h.finishCompact(c, err)
				return
			}
			h.runCompact(m)
		})
		h.publish()
	} else {
		h.runCompact(m)
	}
	return nil
}

func (h *handle) finishCompact(c *compactRequest, err error) {
	r := &h.routes
	if r.control.phase == controlCompact && r.control.compact == c {
		r.control = routeControl{}
	}
	h.publish()
	c.peer.reply(c.id, nil, routeError(err))
}

func (h *handle) runCompact(m catalog.NativeRef) {
	r := &h.routes
	w, epoch, id := r.writer, r.epoch, h.logicalID
	caps, request := h.ownerCapabilities(), r.control.compact
	if !h.writerMatchesRef(m) {
		h.finishCompact(request, logicalUnavailable("binding_changed"))
		return
	}
	if err := checkCompact(caps, request.instructions); err != nil {
		h.finishCompact(request, err)
		return
	}
	if r.live.compacting() {
		h.finishCompact(request, driver.ErrBusy)
		return
	}
	draft := h.creation != nil
	h.publish()
	h.ops.Go(func() {
		// A disconnected requester must not cancel or replay an admitted turn.
		ctx := h.s.ctx
		var err error
		if draft {
			var d catalog.Intent
			d, err = h.s.index.DraftReceipt(ctx, id)
			if err == nil && (d.Received == nil || *d.Received != m.Key || d.Instance != m.Instance) {
				err = logicalUnavailable("binding_changed")
			}
		} else {
			var current catalog.NativeRef
			current, err = h.s.index.NativeRef(ctx, id)
			if err == nil && (!current.Present() || current != m) {
				err = logicalUnavailable("binding_changed")
			}
			if err == nil && caps.RequireAppliedSelection && !h.s.index.SelectionApplied(ctx, id, m.Key) {
				err = logicalUnavailable("logical_session_required")
			}
		}
		if err == nil {
			err = h.s.index.CheckTail(ctx, id)
		}
		if err == nil {
			err = w.Compact(ctx, request.instructions)
		}
		compactErr := func(detached bool) error {
			switch {
			case errors.Is(err, driver.ErrDeliveryUnknown):
				return logicalUnavailable("delivery_unknown")
			case detached || r.writer != w || r.epoch != epoch || h.logicalID != id || r.writeFenced():
				return logicalUnavailable("binding_changed")
			default:
				return err
			}
		}
		if !h.post(func() {
			h.finishCompact(request, compactErr(false))
		}) {
			request.peer.reply(request.id, nil, routeError(compactErr(true)))
		}
	})
}
