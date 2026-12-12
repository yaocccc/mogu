package daemon

import (
	"cmp"
	"context"
	"errors"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

type compactRequest struct {
	peer *peer
	id   uint64
}

// Compact the native owner, never the tab's prospective model route. Reserve
// the actor's write slot across both cold resume and the entire native turn.
func (h *handle) compactRoute(p *peer, request uint64, v proto.CompactParams) error {
	r := &h.routes
	switch {
	case r.bindingClosing() || r.transferCleaning || r.transition.Load():
		return logicalUnavailable("binding_closing")
	case r.hasDebt() || r.unresolved() || r.checkpoint != nil:
		return catalog.ErrUnresolved
	case r.hasWork() || r.settle != nil || r.legacySetting || h.busy() || len(r.questions) != 0:
		return driver.ErrBusy
	case h.owner != "":
		return problem(proto.CodeReadOnly, "session owned by another writer")
	case r.historyGap || h.availability != "available":
		return logicalUnavailable("history_unavailable")
	case !validExecutionCWD(h.state.Cwd):
		return logicalUnavailable("unlocated_cwd")
	}
	m, err := h.routeMember(p)
	if err != nil {
		return err
	}
	if m.Key.Kind != "codex" || m.Availability != "available" {
		return logicalUnavailable("read_only")
	}
	if v.Instructions != "" {
		return problem(proto.CodeBadRequest, "Codex does not support custom compaction instructions; use /compact without arguments")
	}
	inst, err := h.s.backends.Writer(m.Instance)
	if err != nil {
		return err
	}
	if !inst.Capabilities.Compact {
		return logicalUnavailable("unsupported_compaction")
	}
	if h.s.blockedRouteWriter(m.Instance, m.Key) {
		return logicalUnavailable("cleanup_pending")
	}
	r.compact = &compactRequest{peer: p, id: request}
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
	c := h.routes.compact
	h.routes.compact = nil
	h.publish()
	c.peer.reply(c.id, nil, routeError(err))
}

func (h *handle) runCompact(m catalog.Member) {
	r := &h.routes
	w, epoch, id := r.writer, r.epoch, h.logicalID
	if w.Source().Key != m.Key || cmp.Or(r.writerInstance, h.source) != m.Instance {
		h.finishCompact(logicalUnavailable("binding_changed"))
		return
	}
	segmented := h.segmented()
	h.publish()
	h.ops.Go(func() {
		// A disconnected requester must not cancel or replay an admitted turn.
		current, err := h.s.index.CurrentMember(h.s.ctx, id)
		if err == nil && current != m {
			err = logicalUnavailable("binding_changed")
		}
		if err == nil {
			err = h.s.index.CheckTail(h.s.ctx, id)
		}
		if err == nil {
			err = w.Compact(h.s.ctx)
		}
		// Only legacy mixed histories have an open segment to checkpoint.
		var g catalog.Segment
		var b catalog.Boundary
		var end uint64
		var progressErr error
		if err == nil && segmented {
			ctx, cancel := context.WithTimeout(h.s.ctx, startTimeout)
			g, b, end, progressErr = h.s.currentProgress(ctx, id, w)
			cancel()
		}
		h.post(func() {
			switch {
			case errors.Is(err, driver.ErrDeliveryUnknown):
				err = logicalUnavailable("delivery_unknown")
			case r.writer != w || r.epoch != epoch || h.logicalID != id || r.bindingClosing():
				err = logicalUnavailable("binding_changed")
			case err == nil && segmented:
				if progressErr != nil || h.s.ledger.Checkpoint(h.s.ctx, g, b, end) != nil {
					r.checkpoint = &checkpointBarrier{w: w, epoch: epoch}
					err = logicalUnavailable("history_checkpoint_unverified")
				}
			}
			h.finishCompact(err)
		})
	})
}
