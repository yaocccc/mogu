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

// Manual compaction is an immediate control operation on a live, idle writer.
// Never start a cold writer for compaction; concurrent or incompatible requests
// fail immediately rather than entering a waiting queue.
func (h *handle) compactRoute(p *peer, request uint64, v proto.CompactParams) error {
	r := &h.routes
	caps := h.ownerCapabilities()
	if err := checkCompact(caps, v.Instructions); err != nil {
		return err
	}
	if r.writeFenced() || r.mutating() {
		return logicalUnavailable("binding_closing")
	}
	if r.hasDebt() || r.unresolved() {
		return catalog.ErrUnresolved
	}
	if r.opening != "" || r.control.phase == controlOpening || h.phase == proto.PhaseStarting {
		return driver.ErrBusy
	}
	if r.writer == nil || h.phase != proto.PhaseLive {
		return logicalUnavailable("writer_inactive")
	}
	if h.compactBusy() {
		return driver.ErrBusy
	}
	m, err := h.nativeOwner(p, true)
	if err != nil {
		return err
	}
	if !h.writerMatchesRef(m) {
		return logicalUnavailable("binding_changed")
	}
	c := &compactRequest{peer: p, id: request, instructions: v.Instructions}
	r.control = routeControl{phase: controlCompact, compact: c}
	w, epoch, id, draft := r.writer, r.epoch, h.logicalID, h.creation != nil
	h.publish()
	h.ops.Go(func() {
		// A disconnected requester must not cancel or replay an admitted operation.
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
			err = w.Compact(ctx, c.instructions)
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
			h.finishCompact(c, compactErr(false))
		}) {
			c.peer.reply(c.id, nil, routeError(compactErr(true)))
		}
	})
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
