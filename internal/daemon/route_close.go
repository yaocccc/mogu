package daemon

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

var errStaleOperation = logicalUnavailable("stale_operation")

func (r *routeState) activePendingRecovery(id string) *pendingInputRecovery {
	rec := r.pendingRecovery
	// An abort ACK is not an end. Until the same run settles, a new Stop
	// must still interrupt the live target. A missing verdict on its own
	// does not mean that another run has started.
	p := r.settle
	if rec == nil || p == nil || !r.matchesWriter(rec.writer, rec.epoch) || r.closing() {
		return nil
	}
	if len(r.turns[""]) == 0 || r.turns[""][0].ID != rec.operation {
		return nil
	}
	if p.w != rec.writer || p.epoch != rec.epoch || p.operation != rec.operation || r.lastStartSeq > rec.turnSeq {
		return nil
	}
	if id != "" && rec.operation != id {
		return nil
	}
	return rec
}

func (h *handle) checkStopTarget(ref proto.SessionRef) error {
	if ref.BindingEpoch != nil && *ref.BindingEpoch != h.routes.epoch {
		return logicalUnavailable("stale_binding")
	}
	if ref.Operation != "" && h.routes.stopTarget(ref.Operation).Operation == "" && h.routes.activePendingRecovery(ref.Operation) == nil {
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

// Resolve a requested operation (or the current one) both at admission and
// after the write barrier. A live ACK awaiting persistence still owns its turn.
func (r *routeState) stopTarget(id string) execution.StopTarget {
	// An unkeyed end retires the whole turn, including a pending steer.
	if r.settle != nil {
		return execution.StopTarget{}
	}
	if j := r.sending; j != nil && (id == "" || j.op.ID == id) {
		// A steer shares the primary turn even before its ACK.
		if j.op.Intent == "steer" && len(r.turns) == 1 {
			for turn := range r.turns {
				return execution.StopTarget{Operation: j.op.ID, Turn: turn}
			}
		}
		return execution.StopTarget{Operation: j.op.ID}
	}
	for _, j := range r.requests {
		if id == "" || j.op.ID == id {
			return execution.StopTarget{Operation: j.op.ID}
		}
	}
	for turn, ops := range r.turns {
		for _, op := range ops {
			if id == "" || op.ID == id {
				return execution.StopTarget{Operation: op.ID, Turn: turn}
			}
		}
	}
	if d := r.acceptedDebt; d != nil && (id == "" || d.op.ID == id) && r.acceptedFor(r.writer, d.receipt.TurnID) {
		if _, ended := r.earlyEnd[d.receipt.TurnID]; !ended {
			return execution.StopTarget{Operation: d.op.ID, Turn: d.receipt.TurnID}
		}
	}
	return execution.StopTarget{}
}

func (h *handle) stopGuard(w *execution.Session, ref proto.SessionRef) func() (execution.StopTarget, error) {
	r := &h.routes
	compact, epoch, logical := r.control.compact, r.epoch, h.logicalID
	target := r.stopTarget(ref.Operation)
	if target.Operation != "" {
		r.stopOperation = target.Operation
		if ops := r.turns[target.Turn]; len(ops) != 0 {
			r.stopOperation = ops[0].ID
		}
	}
	if ref.BindingEpoch == nil && ref.Operation == "" && compact == nil {
		return nil
	}
	return func() (execution.StopTarget, error) {
		result := target
		valid, _ := askActor(context.Background(), h, func() bool {
			if !r.matchesWriter(w, epoch) || h.logicalID != logical || r.closing() {
				return false
			}
			// A compact has no submission ID. Fence a late abort by the
			// exact request so it cannot interrupt a later compaction on the same writer.
			if compact != nil {
				return r.control.phase == controlCompact && r.control.compact == compact
			}
			if target.Operation == "" {
				return false
			}
			result = r.stopTarget(target.Operation)
			_, ended := r.earlyEnd[result.Turn]
			return !ended && result.Operation != "" && (target.Turn == "" || result.Turn == target.Turn)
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
	// A parent may stop only its own dispatch. Native Stop can cancel all
	// requests, including a second write still crossing the admission barrier.
	if p.delegateParent != "" && len(r.requests) != 0 && (len(r.requests) > 1 || r.sending != nil) {
		p.reply(f.ID, nil, logicalUnavailable("writer_busy"))
		return
	}
	w := r.writer
	rec := r.activePendingRecovery(f.ref.Operation)
	var ready <-chan struct{}
	if r.sending != nil {
		ready = r.sending.admitted
	}
	prior, turnSeq := r.stopOperation, r.turnSeq
	reports := maps.Clone(h.quiet.reports)
	allowed := maps.Clone(r.delegatedSteers)
	live, prefix, ref, seq := r.stream.live, r.forkPrefix, h.nativeRef, h.pendingHistorySeq
	checkReports := live != nil && h.writerMatchesRef(ref) && r.stream.source == w.Source() &&
		prefix.Through == r.tail && live.hasReportEcho()
	epoch := r.epoch
	var check func() (execution.StopTarget, error)
	var targetOp string
	if rec != nil {
		turnSeq = rec.turnSeq
		targetOp = rec.operation
	} else {
		check = h.stopGuard(w, f.ref)
		targetOp = r.stopOperation
	}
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
		var e error
		if rec == nil {
			e = w.StopChecked(ctx, check)
			if check != nil && (errors.Is(e, execution.ErrStaleOperation) || errors.Is(e, driver.ErrClosed)) {
				e = errStaleOperation
			}
		}
		// Keep the admission fence through recovery. An internal interrupt
		// has no editor to receive text, so it may only clear queues proven
		// to contain solely its own delegated steers. A recovery error cannot
		// undo an acknowledged stop or change a submission receipt.
		var result proto.SessionAbortResult
		replyErr := e
		if e == nil {
			if p.delegateParent == "" {
				result.Draft, replyErr = w.RecoverPendingInput(ctx, turnSeq, reports)
			} else {
				replyErr = w.ClearPendingInput(ctx, turnSeq, allowed)
			}
		}
		// Stop can return before HistoryStable. While dispatch is fenced, look
		// up persisted echoes only; this read must never advance the live tail.
		var stopped session.ProjectedSpan
		if replyErr == nil && checkReports {
			if i, ok := h.s.backends.Lookup(ref.Instance); ok && i.Driver != nil {
				span := driver.Span{After: prefix.Through}
				prep := session.TimelinePreparation().WithDeferLargeItems(maxHistoryBytes)
				stopped, _ = readRouteSpan(ctx, i.Driver, ref.Key, span, prep)
			}
		}
		if !h.post(func() {
			if len(stopped.UserEchoes) != 0 && r.acceptsEvent(w, r.stream.source) && r.stream.live == live &&
				h.nativeRef == ref && h.pendingHistorySeq == seq && r.forkPrefix == prefix && r.tail == prefix.Through &&
				(prefix.Through == "" || stopped.AfterFingerprint == prefix.Fingerprint) {
				h.rememberStoppedReports(stopped)
			}
			// A rejected retry cannot disprove an earlier unanswered Stop.
			if e != nil && !errors.Is(e, driver.ErrDeliveryUnknown) && r.stopOperation != prior {
				r.stopOperation = ""
			}
			if e == nil || r.stopOperation != "" && r.interrupted {
				h.stopDelegateWakes()
				r.stopOperation = ""
			}
			if e == nil && replyErr == nil && r.pendingRecovery == rec {
				r.pendingRecovery = nil
			} else if rec == nil && e == nil && replyErr != nil && targetOp != "" &&
				r.matchesWriter(w, epoch) && r.lastStartSeq <= turnSeq &&
				len(r.turns[""]) != 0 && r.turns[""][0].ID == targetOp {
				r.pendingRecovery = &pendingInputRecovery{writer: w, epoch: epoch, operation: targetOp, turnSeq: turnSeq}
			}
			r.stopping, r.interrupted = false, false
			if e == nil && r.settle != nil {
				h.probeRouteSettlement()
			}
			h.drainTailHistory()
			h.publish()
			p.reply(f.ID, result, routeError(replyErr))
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
	h.routes.delegatedSteers = nil
	h.routes.pendingRecovery = nil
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
			pendingWake := park && (r.wakeReady != nil || h.hasParkedReport())
			if driver.BindingReleased(e) {
				h.stopLiveDisplay(true)
				h.dropRouteDialogs(w)
			}
			// If writer_closed failed to settle a send, its callback cannot
			// clear it after detach. Keep new submissions fenced.
			saved := r.sending == nil && h.creation == nil && h.logicalID != "" &&
				h.nativeRef.Key.ID != "" && (r.cleanupOnly || h.nativeRef.Key == w.Source().Key)
			if r.applyRelease(e, mode, saved) {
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
					// A pending mutation needs the actor until commit. Give reports
					// waiting on publish or runParked the normal cold grace.
					if pendingWake {
						h.touch()
					} else if policy.RetireUnwatched && !r.mutating() && !r.hasDebt() && h.creation == nil && len(h.subs) == 0 {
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
