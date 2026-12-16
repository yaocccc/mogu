package daemon

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
)

var errStaleOperation = logicalUnavailable("stale_operation")

func (h *handle) checkStopTarget(ref proto.SessionRef) error {
	if ref.BindingEpoch != nil && *ref.BindingEpoch != h.routes.epoch {
		return logicalUnavailable("stale_binding")
	}
	if ref.Operation != "" && !h.currentRouteOperation(ref.Operation) {
		return errStaleOperation
	}
	return nil
}
func (h *handle) stopFrameTarget(f sessionCall) error {
	if f.Method != proto.MethodSessionClose && f.Method != proto.MethodSessionAbort {
		return nil
	}
	if err := h.checkStopTarget(f.ref); err != nil {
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
	compact := h.routes.compact
	if ref.BindingEpoch == nil && ref.Operation == "" && compact == nil {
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
		valid, _ := askActor(context.Background(), h, func() bool {
			r := &h.routes
			if r.writer != w || r.epoch != epoch || h.logicalID != logical || r.closing != nil {
				return false
			}
			// A compact has no submission ID. Fence a late abort by the
			// exact request, including two compactions on the same writer.
			if compact != nil {
				return r.compact == compact
			}
			if id == "" || !h.currentRouteOperation(id) {
				return false
			}
			for pending := r.settle; pending != nil; pending = pending.next {
				if pending.ids[id] {
					return false
				}
			}
			// Pi's first turn can end before its ACK, under the empty key.
			if _, ended := r.earlyEnd[target]; ended {
				return false
			}
			if turn, found := h.operationTurn(id); found {
				if target != "" && target != turn {
					return false
				}
				result.Turn = turn
			}
			return true
		})
		if !valid {
			return result, errStaleOperation
		}
		return result, nil
	}
}

// Keep next behind the send/stop barrier even if the turn ends while the
// guard waits. A stale target releases only this fence, never another pause.
func (h *handle) abortRouteWriter(p *peer, f sessionCall) {
	r := &h.routes
	w, epoch := r.writer, r.epoch
	var ready <-chan struct{}
	if r.sending != nil {
		ready = r.sending.admitted
	}
	check := h.stopGuard(w, f.ref)
	r.stopping = true
	h.publish()
	// A settled turn does not guarantee an abort ACK. Bound both waits
	// together; timeout still pauses the queue until explicit recovery.
	h.goWithTimeout(p.ctx, 5*time.Second, func(ctx context.Context) {
		if ready != nil {
			select {
			case <-ready:
			case <-ctx.Done():
			}
		}
		e := w.StopChecked(ctx, check)
		if check != nil && (errors.Is(e, execution.ErrStaleOperation) || errors.Is(e, driver.ErrClosed)) {
			e = errStaleOperation
		}
		h.post(func() {
			r.stopping = false
			if r.writer == w && r.epoch == epoch && !errors.Is(e, errStaleOperation) {
				r.unverifiedTurn = ""
				r.paused = true
			}
			h.pumpRoute()
			h.publish()
			p.reply(f.ID, nil, routeError(e))
		})
	})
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
			h.client = nil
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

// Only a forced close can cancel queued submissions or interrupt a turn.
// Even force must wait for a pending dispatch to reach its delivery boundary.
func (h *handle) prepareRouteClose(ctx context.Context, force bool) error {
	r := &h.routes
	if !force {
		switch {
		case r.checkpoint != nil:
			return logicalUnavailable("history_checkpoint_unverified")
		case r.hasDebt():
			return catalog.ErrUnresolved
		case h.client != nil || r.writer != nil:
			if err := h.s.index.CheckTail(ctx, h.logicalID); err != nil {
				return err
			}
		}
		if !r.hasWork() {
			return nil
		}
	} else if r.sending == nil || r.sending.op.State == "send_attempting" {
		for len(r.queue) > 0 {
			if _, err := h.cancelRoute(r.queue[0].op.ID); err != nil {
				return err
			}
		}
		return h.interruptRouteOperations()
	}
	return problem(proto.CodeBusy, "pending route operation")
}

// Confirm off the actor, accepting the observation only for the original
// writer with no intervening activity. A file edit must also pass its
// catalog checks on both sides of the native idle query.
func (h *handle) probeRouteIdle(parent context.Context, check func(context.Context) error, then func(bool)) {
	w, epoch, activity := h.routes.writer, h.routes.epoch, h.routes.activity
	h.goWithTimeout(parent, 5*time.Second, func(ctx context.Context) {
		valid := func() bool { return check == nil || check(ctx) == nil }
		idle := valid() && checkWriterIdle(ctx, w) == nil && valid()
		h.post(func() { then(idle && h.routes.writer == w && h.routes.epoch == epoch && h.routes.activity == activity) })
	})
}

func (h *handle) confirmRouteClose(p *peer, f proto.Frame) {
	w := h.routes.writer
	busy := func() { p.reply(f.ID, nil, problem(proto.CodeBusy, "writer busy")) }
	if w == nil || !w.CanConfirmIdle() || h.busy() {
		busy()
		return
	}
	h.routes.closing = w
	h.publish()
	h.probeRouteIdle(p.ctx, nil, func(idle bool) {
		if idle && h.routes.closing == w && !h.busy() && !h.routes.hasWork() {
			h.releaseClosedRoute(func(err error) { p.reply(f.ID, nil, routeError(err)) })
			return
		}
		if h.routes.closing == w {
			h.routes.closing = nil
			h.publish()
		}
		busy()
	})
}
func (h *handle) releaseClosedRoute(reply func(error)) { h.releaseClosingRoute(false, reply) }
func (h *handle) releaseClosingRoute(force bool, reply func(error)) {
	epoch := h.routes.epoch
	w, instance := h.routes.writer, cmp.Or(h.routes.writerInstance, h.source)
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
