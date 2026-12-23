package daemon

import (
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

type compactRequest struct {
	peer         *peer
	id           uint64
	instructions string
}

// Manual compaction is an immediate control operation on a live, idle,
// published writer. Never start a cold writer or compact an unpublished draft;
// concurrent or incompatible requests fail immediately without queuing.
func (h *handle) compactRoute(p *peer, request uint64, v proto.CompactParams) error {
	r := &h.routes
	caps := h.ownerCapabilities()
	if err := checkCompact(caps, v.Instructions); err != nil {
		return err
	}
	if h.creation != nil {
		return logicalUnavailable("writer_inactive")
	}
	if h.phase == proto.PhaseStarting || r.opening != "" || r.control.phase == controlOpening {
		return driver.ErrBusy
	}
	m, err := h.nativeOwner(p, true)
	if err != nil {
		return err
	}
	if r.writer == nil || h.phase != proto.PhaseLive {
		return logicalUnavailable("writer_inactive")
	}
	if h.compactBusy() {
		return driver.ErrBusy
	}
	if !h.writerMatchesRef(m) {
		return logicalUnavailable("binding_changed")
	}
	c := &compactRequest{peer: p, id: request, instructions: v.Instructions}
	r.control = routeControl{phase: controlCompact, compact: c}
	w, epoch, id := r.writer, r.epoch, h.logicalID
	h.publish()
	h.ops.Go(func() {
		// A disconnected requester must not cancel or replay an admitted operation.
		ctx := h.s.ctx
		current, err := h.s.index.NativeRef(ctx, id)
		if err == nil && (!current.Present() || current != m) {
			err = logicalUnavailable("binding_changed")
		}
		if err == nil && caps.RequireVerifiedSettings && !h.s.index.SettingsVerified(ctx, id, m.Key) {
			err = logicalUnavailable("logical_session_required")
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
