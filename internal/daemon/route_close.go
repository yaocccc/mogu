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
func (h *handle) checkCloseTarget(ref proto.SessionRef) error {
	if err := h.checkStopTarget(ref); err != nil {
		return err
	}
	// Logical native mutation keeps its admission fence through the file
	// transaction, even after releasing the writer and its closing token.
	if h.routes.closing() || h.routes.mutating() {
		return logicalUnavailable("binding_closing")
	}
	return nil
}

// An unkeyed end cannot settle a prompt before its matching start.
// Do not issue an abort whose only effect would be such an orphan end.
func (r *routeState) abortPending() bool {
	if r.sending != nil && r.sending.op.State != "send_attempting" {
		return true
	}
	if r.writer == nil || !r.writer.ExecutionPolicy().UnkeyedTurns || r.unkeyedStarted || r.settle != nil {
		return false
	}
	_, ended := r.earlyEnd[""]
	return !ended && (len(r.turns[""]) != 0 || r.acceptedFor(r.writer, "") || r.sending != nil && r.sending.op.Intent == "next")
}

func (h *handle) stopGuard(w *execution.Session, ref proto.SessionRef) func() (execution.StopTarget, error) {
	compact := h.routes.control.compact
	id, epoch, logical := ref.Operation, h.routes.epoch, h.logicalID
	if id == "" {
		if j := h.routes.sending; j != nil {
			id = j.op.ID
		} else if len(h.routes.requests) != 0 {
			id = h.routes.requests[0].op.ID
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
	// A steer shares the primary turn's interruption, even before its ACK.
	primary, target := id, ""
	for k, ops := range h.routes.turns {
		for _, op := range ops {
			if op.ID == id || h.routes.sending != nil && h.routes.sending.op.ID == id && h.routes.sending.op.Intent == "steer" {
				primary, target = ops[0].ID, k
				break
			}
		}
	}
	if ref.BindingEpoch == nil && ref.Operation == "" && compact == nil {
		if primary != "" {
			h.routes.stopOperation = primary
		}
		return nil
	}
	return func() (execution.StopTarget, error) {
		result := execution.StopTarget{Operation: id, Turn: target}
		valid, _ := askActor(context.Background(), h, func() bool {
			r := &h.routes
			if !r.matchesWriter(w, epoch) || h.logicalID != logical || r.closing() {
				return false
			}
			// A compact has no submission ID. Fence a late abort by the
			// exact request so it cannot interrupt a later compaction on the same writer.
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
			r.stopOperation = primary
			return true
		})
		if !valid {
			return result, errStaleOperation
		}
		return result, nil
	}
}

// Fence new submissions until the stop guard and native abort finish.
func (h *handle) abortRouteWriter(p *peer, f sessionCall) {
	r := &h.routes
	w := r.writer
	var ready <-chan struct{}
	if r.sending != nil {
		ready = r.sending.admitted
	}
	prior := r.stopOperation
	check := h.stopGuard(w, f.ref)
	r.stopping = true
	h.publish()
	// A settled turn does not guarantee an abort ACK. Bound both waits
	// together without treating timeout as a terminal receipt.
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
		if !h.post(func() {
			// While Stop is pending, r.stopping holds wakes without discarding them.
			if e == nil {
				h.stopDelegateWakes()
				r.stopOperation = ""
			} else if !errors.Is(e, driver.ErrDeliveryUnknown) && r.stopOperation != prior {
				// Rejecting a retry cannot disprove an earlier, unanswered Stop.
				r.stopOperation = ""
			}
			r.stopping = false
			h.drainTailHistory()
			h.publish()
			p.reply(f.ID, nil, routeError(e))
		}) {
			p.reply(f.ID, nil, logicalUnavailable("session_closed"))
		}
	})
}

// Only a forced close can interrupt a turn.
// Even force must wait for a pending dispatch to reach its delivery boundary.
func (h *handle) prepareRouteClose(force bool, tail func() error) error {
	r := &h.routes
	if r.opening != "" {
		return problem(proto.CodeBusy, "writer opening")
	}
	if !force {
		switch {
		case r.hasDebt():
			return catalog.ErrUnresolved
		case r.writer != nil:
			if err := tail(); err != nil {
				return err
			}
		}
		if !r.inFlight() {
			return nil
		}
	} else if r.sending == nil || r.sending.op.State == "send_attempting" {
		return h.interruptRouteOperations()
	}
	return problem(proto.CodeBusy, "pending route operation")
}

// Confirm off the actor, accepting the observation only for the original
// writer, activity and close attempt. Background idle checks don't fence
// admission, but a new close attempt still invalidates their observation.
// File edits also check the catalog on both sides of the native query.
func (h *handle) probeRouteIdle(parent context.Context, check func(context.Context) error, then func(bool)) {
	h.probeRouteIdleLost(parent, check, then, nil)
}

func (h *handle) probeRouteIdleLost(parent context.Context, check func(context.Context) error, then func(bool), lost func()) {
	r := &h.routes
	proof := r.idleProof()
	h.goWithTimeout(parent, 5*time.Second, func(ctx context.Context) {
		valid := func() bool { return check == nil || check(ctx) == nil }
		idle := valid()
		if idle {
			ok, err := proof.writer.ConfirmRelease(ctx)
			idle = err == nil && ok && valid()
		}
		if !h.post(func() {
			then(idle && r.idleProof() == proof)
		}) && lost != nil {
			lost()
		}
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
	closed := func() { p.reply(f.ID, nil, logicalUnavailable("session_closed")) }
	h.probeRouteIdleLost(p.ctx, nil, func(idle bool) {
		if idle && !h.busy() && !h.routes.inFlight() {
			h.releaseRouteWriterLost(releaseGraceful, func(err error) { p.reply(f.ID, nil, routeError(err)) }, closed)
			return
		}
		if h.routes.finishClose(probe) {
			h.publish()
		}
		busy()
	}, closed)
}

type releaseMode uint8

const (
	releaseGraceful releaseMode = iota
	releaseForce
	releaseExited
)

func (h *handle) releaseRouteWriter(mode releaseMode, reply func(error)) {
	h.releaseRouteWriterLost(mode, reply, nil)
}

func (h *handle) releaseRouteWriterLost(mode releaseMode, reply func(error), lost func()) {
	force, exited := mode == releaseForce, mode == releaseExited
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
			r.writerLost()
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
	h.routes.settle = nil
	h.ops.Go(func() {
		e := h.releaseRouteInstance(w, instance)
		if !h.post(func() {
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
			if writerReleased(e) {
				h.stopLiveDisplay(true)
				h.dropRouteDialogs(w)
			}
			// If writer_closed failed to settle a send, its callback cannot
			// clear it after detach. Keep new submissions fenced.
			saved := r.sending == nil && h.creation == nil && h.logicalID != "" &&
				h.nativeRef.Key.ID != "" && h.nativeRef.Key == w.Source().Key
			if r.applyRelease(e, force, exited, saved) {
				h.phase, h.failure = proto.PhaseFailed, "writer exited"
				h.reconcileIdleTail()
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
					if policy.RetireUnwatched && !r.mutating() && !r.hasDebt() && h.creation == nil && len(h.subs) == 0 {
						h.retire("closed")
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
		}) && lost != nil {
			lost()
		}
	})
}
