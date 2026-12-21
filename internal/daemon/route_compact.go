package daemon

import (
	"cmp"
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

type compactRequest struct {
	peer    *peer
	id      uint64
	params  proto.CompactParams
	inPlace bool
}

// Reserve the write slot across cold resume and the entire native operation.
// Only writers with ordered command semantics may accept a pipeline; every
// queued request is rechecked against the same owner before it executes.
func (h *handle) compactRoute(p *peer, request uint64, v proto.CompactParams) error {
	r := &h.routes
	caps := h.ownerCapabilities()
	if r.control.phase == controlCompact && caps.CompactInPlace && r.writer != nil {
		if err := checkCompact(caps, v); err != nil {
			return err
		}
		total := len(v.Instructions)
		for _, c := range r.compactions {
			total += len(c.params.Instructions)
		}
		if len(r.compactions) >= maxParkedCalls || total > rpcReadLimit {
			return driver.ErrBusy
		}
		v.Target = &proto.ActionTarget{Phase: h.phase, BindingEpoch: r.epoch, SelectionVersion: r.version}
		r.compactions = append(r.compactions, compactRequest{p, request, v, caps.CompactInPlace})
		return nil
	}
	if h.compactBusy() {
		return driver.ErrBusy
	}
	if err := checkCompact(caps, v); err != nil {
		return err
	}
	m, err := h.explicitOwner(p)
	if err != nil {
		return err
	}
	r.control = routeControl{phase: controlCompact, compact: &compactRequest{p, request, v, caps.CompactInPlace}}
	if r.writer == nil {
		h.openRouteWriter(m, func(err error) {
			if err != nil {
				if errors.Is(err, driver.ErrBusy) {
					err = problem(proto.CodeReadOnly, "native writer unavailable")
				}
				h.finishCompact(err)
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

func (h *handle) finishCompact(err error) {
	r := &h.routes
	c := r.control.compact
	r.control = routeControl{}
	if err == nil && len(r.compactions) != 0 {
		next := r.compactions[0]
		r.compactions[0] = compactRequest{}
		r.compactions = r.compactions[1:]
		e := h.checkActionTarget(next.params.Target)
		if e == nil {
			e = h.compactRoute(next.peer, next.id, next.params)
		}
		if e != nil {
			next.peer.reply(next.id, nil, routeError(e))
		}
	}
	if r.control.phase != controlCompact {
		for _, pending := range r.compactions {
			pending.peer.reply(pending.id, nil, logicalUnavailable("binding_changed"))
		}
		r.compactions = nil
	}
	h.publish()
	c.peer.reply(c.id, nil, routeError(err))
}

func (h *handle) runCompact(m catalog.Member) {
	r := &h.routes
	w, epoch, id := r.writer, r.epoch, h.logicalID
	caps, request := h.ownerCapabilities(), r.control.compact
	if w.Source().Key != m.Key || w.Source().Epoch != epoch || cmp.Or(r.writerInstance, h.source) != m.Instance {
		h.finishCompact(logicalUnavailable("binding_changed"))
		return
	}
	if err := checkCompact(caps, request.params); err != nil {
		h.finishCompact(err)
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
			var current catalog.Member
			current, err = h.s.index.CurrentMember(ctx, id)
			if err == nil && current != m {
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
			err = w.Compact(ctx, request.params.Instructions)
		}
		h.post(func() {
			switch {
			case errors.Is(err, driver.ErrDeliveryUnknown):
				err = logicalUnavailable("delivery_unknown")
			case r.writer != w || r.epoch != epoch || h.logicalID != id || r.writeFenced():
				err = logicalUnavailable("binding_changed")
			}
			h.finishCompact(err)
		})
	})
}
