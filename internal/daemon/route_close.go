package daemon

import (
	"context"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/execution"

	"github.com/yaocccc/mogu/internal/proto"
)

func (h *handle) checkStopTarget(ref proto.SessionRef) error {
	if ref.BindingEpoch != nil && *ref.BindingEpoch != h.routes.epoch {
		return logicalUnavailable("stale_binding")
	}
	if ref.Operation != "" && !h.currentRouteOperation(ref.Operation) {
		return logicalUnavailable("stale_operation")
	}
	return nil
}
func (h *handle) stopFrameTarget(f proto.Frame) error {
	if f.Method != proto.MethodSessionClose && f.Method != proto.MethodSessionAbort {
		return nil
	}
	var ref proto.SessionRef
	if e := decode(f.Params, &ref); e != nil {
		return e
	}
	if err := h.checkStopTarget(ref); err != nil {
		return err
	}
	// Logical native mutation keeps its admission fence through the file
	// transaction, even after releasing the writer and its closing token.
	if f.Method == proto.MethodSessionClose && (h.routes.closing != nil || h.routes.releasing != nil || h.routes.piClosing != nil || h.routes.legacySetting && h.routes.transition.Load()) {
		return logicalUnavailable("binding_closing")
	}
	return nil
}
func (h *handle) stopGuard(w *execution.Session, ref proto.SessionRef) func() (execution.StopTarget, error) {
	if ref.BindingEpoch == nil && ref.Operation == "" {
		return nil
	}
	id, epoch, logical := ref.Operation, h.routes.epoch, h.logicalID
	if id == "" {
		if j := h.routes.sending; j != nil {
			id = j.op.ID
		} else {
			for _, ops := range h.routes.turns {
				if len(ops) > 0 {
					id = ops[0].ID
					break
				}
			}
		}
	}
	// For steer the target turn is already known before the steer ACK.
	target := ""
	for k, ops := range h.routes.turns {
		for _, op := range ops {
			if op.ID == id || h.routes.sending != nil && h.routes.sending.op.ID == id && h.routes.sending.op.Intent == "steer" {
				target = k
				break
			}
		}
	}
	return func() (execution.StopTarget, error) {
		result := execution.StopTarget{Operation: id, Turn: target}
		var err error
		done := make(chan struct{})
		if !h.post(func() {
			defer close(done)
			if h.routes.writer != w || h.routes.epoch != epoch || h.logicalID != logical || h.routes.closing != nil || id == "" || !h.currentRouteOperation(id) {
				err = logicalUnavailable("stale_operation")
				return
			}
			if pending := h.routes.settle; pending != nil && pending.ids[id] {
				err = logicalUnavailable("stale_operation")
				return
			}
			for _, pending := range h.routes.settleNext {
				if pending.ids[id] {
					err = logicalUnavailable("stale_operation")
					return
				}
			}
			if _, ended := h.routes.earlyEnd[target]; target != "" && ended {
				err = logicalUnavailable("stale_operation")
				return
			}
			for k, ops := range h.routes.turns {
				for _, op := range ops {
					if op.ID == id {
						if target != "" && target != k {
							err = logicalUnavailable("stale_operation")
						} else {
							result.Turn = k
						}
						return
					}
				}
			}
		}) {
			return result, logicalUnavailable("stale_operation")
		}
		<-done
		return result, err
	}
}

func (h *handle) forceClosePi(reply func(error)) {
	c, epoch := h.client, h.routes.epoch
	h.routes.piClosing = c
	h.batches = nil
	h.phase = proto.PhaseStopping
	h.dialogs = nil
	h.publish()
	h.ops.Go(func() {
		e := c.Close()
		h.post(func() {
			if h.routes.piClosing != c {
				reply(logicalUnavailable("stale_binding"))
				return
			}
			h.routes.piClosing = nil
			if h.client != c || h.routes.epoch != epoch {
				reply(logicalUnavailable("stale_binding"))
				return
			}
			if !c.CleanupPending() {
				h.client = nil
			}
			h.refreshClosedFile()
			h.resetLive()
			h.finishStart(logicalUnavailable("binding_closing"))
			if e != nil {
				h.routes.cleanupFenced = true
				h.phase = proto.PhaseFailed
				h.failure = "cleanup_pending"
				h.publish()
				reply(logicalUnavailable("cleanup_pending"))
				return
			}
			h.routes.cleanupFenced = false
			h.phase = proto.PhaseCold
			h.failure = ""
			h.publish()
			h.reconcilePiTail()
			h.released("closed")
			reply(nil)
		})
	})
}

// Register the generation before probing outside the actor. A native event
// during the probe invalidates its observation even on the same generation.
func (h *handle) confirmRouteClose(p *peer, f proto.Frame) {
	w, epoch, activity := h.routes.writer, h.routes.epoch, h.routes.activity
	if w == nil || !w.CanConfirmIdle() || h.busy() {
		p.reply(f.ID, nil, problem(proto.CodeBusy, "writer busy"))
		return
	}
	h.routes.closing = w
	h.publish()
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(p.ctx, 5*time.Second)
		defer cancel()
		ok, e := w.ConfirmIdle(ctx)
		h.post(func() {
			if h.routes.closing != w || h.routes.writer != w || h.routes.epoch != epoch || h.routes.activity != activity || !ok || e != nil || h.busy() || h.routes.sending != nil || len(h.routes.turns)+len(h.routes.queue) > 0 {
				if h.routes.closing == w {
					h.routes.closing = nil
					h.publish()
				}
				p.reply(f.ID, nil, problem(proto.CodeBusy, "writer busy"))
				return
			}
			h.releaseClosedRoute(func(err error) { p.reply(f.ID, nil, routeError(err)) })
		})
	})
}
func (h *handle) releaseClosedRoute(reply func(error)) { h.releaseClosingRoute(false, reply) }
func (h *handle) releaseClosingRoute(force bool, reply func(error)) {
	epoch := h.routes.epoch
	w, instance := h.routes.writer, h.routes.writerInstance
	if instance == "" {
		instance = h.source
	}
	h.routes.closing = w
	h.routes.releasing = w
	if force {
		h.dropRouteDialogs(w)
		h.publish()
	}
	h.clearRouteSettlement()
	h.ops.Go(func() {
		e := h.releaseRouteInstance(w, instance)
		h.post(func() {
			if h.routes.releasing == w {
				h.routes.releasing = nil
			}
			if h.routes.closing == w {
				h.routes.closing = nil
			}
			if force {
				if h.routes.writer != w || h.routes.epoch != epoch {
					reply(logicalUnavailable("stale_binding"))
					return
				}
				h.routes.cleanupFenced = e != nil
				if e != nil {
					h.publish()
					reply(logicalUnavailable("cleanup_pending"))
					return
				}
			}
			if e == nil && h.routes.writer == w {
				h.dropRouteDialogs(w)
				h.routes.writer = nil
				h.phase = proto.PhaseCold
				h.reconcilePiTail()
				h.publish()
			}
			if reply != nil {
				reply(e)
			}
		})
	})
}
