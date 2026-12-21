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
	if f.Method == proto.MethodSessionClose && (h.routes.closing() || h.routes.nativeMutationPending && h.routes.transition.Load()) {
		return logicalUnavailable("binding_closing")
	}
	return nil
}
func (h *handle) stopGuard(w *execution.Session, ref proto.SessionRef) func() (execution.StopTarget, error) {
	compact := h.routes.control.compact
	if ref.BindingEpoch == nil && ref.Operation == "" && compact == nil {
		return nil
	}
	id, epoch, logical := ref.Operation, h.routes.epoch, h.logicalID
	if id == "" {
		if j := h.routes.sending; j != nil {
			id = j.op.ID
		} else {
			for _, ops := range h.routes.turns {
				for _, op := range ops {
					if !h.routes.endedOperation(op.ID) {
						id = op.ID
						break
					}
				}
				if id != "" {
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
			if r.writer != w || r.epoch != epoch || h.logicalID != logical || r.closing() {
				return false
			}
			// A compact has no submission ID. Fence a late abort by the
			// exact request, including two compactions on the same writer.
			if compact != nil {
				return r.control.phase == controlCompact && r.control.compact == compact
			}
			if id == "" || !h.currentRouteOperation(id) {
				return false
			}
			// An unkeyed turn can end before its ACK, under the empty key.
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
				r.paused = true
			}
			h.pumpRoute()
			h.publish()
			p.reply(f.ID, nil, routeError(e))
		})
	})
}

// Only a forced close can cancel queued submissions or interrupt a turn.
// Even force must wait for a pending dispatch to reach its delivery boundary.
func (h *handle) prepareRouteClose(force bool, tail func() error) error {
	r := &h.routes
	if !force {
		switch {
		case r.hasDebt():
			return catalog.ErrUnresolved
		case r.writer != nil:
			if err := tail(); err != nil {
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
// writer, activity and close attempt. Background idle checks don't fence
// admission, but a new close attempt still invalidates their observation.
// File edits also check the catalog on both sides of the native query.
func (h *handle) probeRouteIdle(parent context.Context, check func(context.Context) error, then func(bool)) {
	r := &h.routes
	w, epoch, activity, attempt := r.writer, r.epoch, r.activity, r.close
	h.goWithTimeout(parent, 5*time.Second, func(ctx context.Context) {
		valid := func() bool { return check == nil || check(ctx) == nil }
		idle := valid()
		if idle {
			ok, err := w.ConfirmRelease(ctx)
			idle = err == nil && ok && valid()
		}
		h.post(func() {
			then(idle && r.writer == w && r.epoch == epoch && r.activity == activity && r.close == attempt)
		})
	})
}

func (h *handle) confirmRouteClose(p *peer, f proto.Frame) {
	w := h.routes.writer
	busy := func() { p.reply(f.ID, nil, problem(proto.CodeBusy, "writer busy")) }
	if w == nil || !w.CanConfirmIdle() || h.busy() {
		busy()
		return
	}
	probe, ok := h.routes.beginCloseProbe()
	if !ok {
		busy()
		return
	}
	h.publish()
	h.probeRouteIdle(p.ctx, nil, func(idle bool) {
		if idle && !h.busy() && !h.routes.hasWork() {
			h.releaseClosedRoute(func(err error) { p.reply(f.ID, nil, routeError(err)) })
			return
		}
		if h.routes.finishClose(probe) {
			h.publish()
		}
		busy()
	})
}
func (h *handle) releaseClosedRoute(reply func(error)) { h.releaseClosingRoute(false, reply) }
func (h *handle) releaseClosingRoute(force bool, reply func(error)) {
	h.releaseRouteWriter(force, false, reply)
}

func (h *handle) releaseRouteWriter(force, exited bool, reply func(error)) {
	r := &h.routes
	release, ok := r.beginRelease()
	if !ok {
		if reply != nil {
			reply(logicalUnavailable("binding_closing"))
		}
		return
	}
	w, instance := release.writer, cmp.Or(r.writerInstance, h.source)
	policy := w.ExecutionPolicy()
	// Only orderly shutdown of a live writer can defer admission. An
	// unexpected EOF may also request cleanup, but is already failed.
	park := !force && !exited && h.phase == proto.PhaseLive
	if exited || park {
		if exited {
			// Stream EOF is not a controlled shutdown.
			r.cleanupFenced = true
		} else {
			h.gracefulExit.Store(true)
		}
		h.phase = proto.PhaseStopping
		h.publish()
	} else if force {
		h.dropRouteDialogs(w)
		h.publish()
	}
	h.refreshSelectedFile()
	h.clearRouteSettlement()
	h.ops.Go(func() {
		e := h.releaseRouteInstance(w, instance)
		h.post(func() {
			if !r.finishClose(release) {
				if reply != nil {
					reply(logicalUnavailable("stale_binding"))
				}
				return
			}
			if park {
				h.gracefulExit.Store(false)
				defer h.runParked() // reply to the initiating close first
			}
			if e == nil || e == driver.ErrUnconfirmedExit {
				h.stopLiveDisplay(true)
				h.dropRouteDialogs(w)
				r.writer = nil
			}
			if force || policy.FenceCleanupFailure {
				r.cleanupFenced = exited || e != nil
			}
			if exited || policy.FenceCleanupFailure && e != nil {
				// The key stays fenced against mutation. Only an already
				// bound queue with no ambiguous dispatch can be explicitly
				// resumed after the runtime confirms resource cleanup.
				if exited && e == driver.ErrUnconfirmedExit && h.creation == nil &&
					len(r.queue) > 0 && !r.hasDebt() && !r.inFlight() && !r.unresolved() {
					r.cleanupFenced = false
				}
				h.phase, h.failure = proto.PhaseFailed, "writer exited"
				h.publish()
			} else if e == nil {
				h.refreshSelectedFile()
				h.phase = proto.PhaseCold
				if h.creation != nil && h.finishPrivateDraft() {
					h.retire("closed")
				} else {
					h.reconcileIdleTail()
					h.publish()
					// Logical mutation needs the actor until its transaction
					// commits, even if no client is watching the saved view.
					if policy.RetireUnwatched && !r.nativeMutationPending && !r.hasDebt() && h.creation == nil && len(h.subs) == 0 {
						h.released("closed")
					}
				}
			} else if park {
				h.phase, h.failure = proto.PhaseFailed, "writer cleanup failed"
				h.publish()
			} else if force {
				h.publish()
			}
			if reply != nil {
				if force && e != nil {
					e = logicalUnavailable("cleanup_pending")
				}
				reply(e)
			}
		})
	})
}
