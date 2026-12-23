package daemon

import (
	"cmp"
	"errors"
	"slices"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
)

func (h *handle) cacheOperation(o catalog.Operation) {
	h.routes.presentation.refresh()
	switch o.State {
	case "creating", "create_unknown", "registered", "queued", "send_attempting", "accepted", "unknown":
		out := slices.Clone(h.routes.pending)
		if n := slices.IndexFunc(out, func(v proto.OperationStatus) bool { return v.OperationID == o.ID }); n >= 0 {
			out[n] = statusOf(o)
		} else {
			out = append(out, statusOf(o))
		}
		h.routes.pending = out
	default:
		h.forgetPending(o)
	}
}
func (h *handle) notifyOperation(o catalog.Operation) {
	h.cacheOperation(o)
	h.emitOperation(statusOf(o), nil)
}
func (h *handle) advance(j *routeInput, to, receipt, reason string) error {
	o, e := h.s.ledger.AdvanceOperation(h.s.ctx, j.op.ID, j.op.State, to, receipt, reason)
	// A lost commit result must not leave a cancelled input in the queue.
	// Readback can confirm a cancellation, never grant a send permit.
	if e != nil && to == "cancelled" {
		if row, err := h.s.index.Operation(h.s.ctx, j.op.ID); err == nil && row.LogicalID == j.op.LogicalID && row.State == to {
			o, e = row, nil
		}
	}
	if e == nil {
		j.op = o
		h.notifyOperation(o)
		if o.State != "send_attempting" {
			h.notifySubmitter(j)
		}
	}
	return e
}

// Usually the tab stays on the source until acceptance. A native request
// before ACK is the exception: the submitter needs the target handle now.
func (h *handle) notifySubmitter(j *routeInput) {
	if j == nil || j.sender == nil || j.op.OriginID == "" && j.op.State != "cancelled" {
		return
	}
	if j.op.State == "send_attempting" && j.sender.ctx.Err() != nil {
		if source := h.s.recoveryHandle(j.op.OriginID); source != nil {
			sender, status := j.sender, statusOf(j.op)
			h.ops.Go(func() { source.post(func() { source.notifyReconnected(sender, status) }) })
		}
		return
	}
	if _, subscribed := h.subs[j.sender]; !subscribed {
		j.sender.send(event(proto.EventSessionOperationChanged, statusOf(j.op)))
	}
}

func (h *handle) routeNotWritten(j *routeInput, reason string) {
	h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, reason)
}

// A closed writer's callback can only supply evidence for its own send.
// Never attach it to a live turn or repeat the submitter's reply.
func (h *handle) finishBound(j *routeInput, w *execution.Session, r driver.Receipt, err error) {
	if h.routes.sending == j && j.dispatch == dispatchAwaitReceipt && h.routes.writer == w && h.routes.epoch == w.Source().Epoch {
		reason := ""
		if r.State == driver.NotWritten && errors.Is(err, driver.ErrPreparation) {
			reason = "preparation_failed"
		} else if r.State == driver.NotWritten && errors.Is(err, driver.ErrSettingsUnconfirmed) {
			reason = "settings_unconfirmed"
		}
		h.finishRoute(j, r, reason)
		if r.State == driver.NotWritten && h.file != "" && writerIdentityLost(err) {
			h.failRouteIdentity(w, nil)
		}
		return
	}
	d := h.routes.acceptedDebt
	if d == nil || d.mode != awaitLateReceipt || d.op.ID != j.op.ID || d.writer != w || d.epoch != w.Source().Epoch {
		return
	}
	if r.State == driver.Accepted && r.TurnID != "" {
		d.mode, d.writer, d.receipt = lostReceipt, nil, r
		h.retryAccepted()
		return
	}
	h.routes.acceptedDebt = nil
	if d.op.State == "send_attempting" { // writer_closed itself failed to persist
		_ = h.writeTerminal(j, "unknown", "", "writer_closed")
	}
	h.reconcileIdleTail()
	h.publish()
}

// finishRoute translates the native send result into an operation receipt.
func (h *handle) finishRoute(j *routeInput, r driver.Receipt, reason string) {
	if h.routes.sending != j {
		return
	}
	j.endPreflight()
	h.routes.sending = nil
	h.routes.queue.releaseHeld(j)
	handled := r.State == driver.Accepted && r.Disposition == driver.Handled
	if r.State != driver.Accepted || handled {
		h.routes.discardUnacceptedDisplay()
		h.dropNotice(j.op.ID)
	}
	state := "unknown"
	switch r.State {
	case driver.NotWritten, driver.Rejected:
		state = "failed"
		reason = cmp.Or(reason, "not_accepted")
	case driver.Accepted:
		if r.TurnID == "" && r.Disposition == driver.Started && j.op.Intent != "next" {
			h.routes.startedAck(j.op.ID)
		}
		if r.Disposition == driver.Queued && j.op.Intent != "next" {
			h.routes.nativeQueue.track(j.op.ID, j.v.Text)
		}
		h.routes.active, h.routes.activeThinking = j.op.Route, j.op.Thinking
		state = "accepted"
	}
	var e error
	if state == "accepted" {
		e = h.advance(j, state, r.TurnID, reason)
	} else {
		e = h.writeTerminal(j, state, r.TurnID, reason)
	}
	if e != nil && state == "accepted" {
		w := h.routes.writer
		h.routes.acceptedDebt = &acceptedDebt{
			op: j.op, key: j.member.Key, writer: w, epoch: h.routes.epoch,
			lateTurnReceipt: w != nil && w.ExecutionPolicy().LateTurnReceipt,
			mode:            liveReceipt, receipt: r, retryBackoff: retryBackoff{retry: time.After(time.Second)},
		}
		e = catalog.ErrUnresolved
	}
	if e != nil || state != "accepted" {
		h.routes.paused = true
	} else if handled {
		e = h.writeTerminal(j, "completed", "", "")
		if e == nil {
			h.pumpRoute()
		} else {
			h.routes.paused = true
		}
	} else {
		if j.op.Intent == "next" {
			// A turn ACK does not attest the effective model. A reroute
			// reported for the previous turn cannot label this one.
			h.state.Model = session.ModelInfo{}
		}
		h.readRouteThrough(r.MessageID)
		if h.trackAccepted(j.op, r.TurnID) {
			if n, err := h.s.index.Operation(h.s.ctx, j.op.ID); err == nil {
				j.op = n
			} else {
				e = err
			}
		}
	}
	if e != nil {
		e = catalog.ErrUnresolved
	}
	j.respond(statusOf(j.op), e)
	h.publish()
}
func (h *handle) finishRouteOps(turn string, ok bool, ops, remaining []catalog.Operation) {
	reason := ""
	if !ok {
		reason = "turn_failed"
		h.routes.paused = true
	}
	for _, op := range ops {
		h.finishNotice(op.ID, turn, ok)
	}
	h.settleRouteOps(turn, reason, ops, remaining)
}
func (h *handle) settleRouteOps(turn, reason string, ops, remaining []catalog.Operation) {
	if len(remaining) == 0 {
		delete(h.routes.turns, turn)
		if len(h.routes.turns) == 0 {
			h.endRouteWork()
		}
	} else {
		h.routes.turns[turn] = remaining
	}
	to := "completed"
	switch reason {
	case "":
	case "terminal_unknown":
		to = "accepted"
		h.routes.paused = true
	default:
		to = "failed"
	}
	for _, o := range ops {
		h.routes.nativeQueue.forget(o.ID)
		if h.routes.startedInput == o.ID {
			h.routes.startedInput = ""
		}
		if e := h.writeTerminal(&routeInput{op: o}, to, o.Receipt, reason); e != nil {
			h.routes.paused = true
		}
	}
	h.publish()
	h.pumpRoute()
}

// preflightRetry backs off a requeued next input. It never proves idle:
// the writer must check again before dispatch.
type preflightRetry = retryBackoff

func (h *handle) clearPreflightRetry() {
	h.routes.preflightRetry = nil
}

func (h *handle) retryPreflight() {
	p := h.routes.preflightRetry
	if p == nil {
		return
	}
	p.retry = nil
	if h.routes.queue.len() > 0 && !h.routes.paused && h.busy() {
		p.backoff(100*time.Millisecond, 10*time.Second)
		return
	}
	h.clearPreflightRetry()
	h.pumpRoute()
}

// A next input can lose its idle slot while the preflight read is in
// progress. Keep the original operation ahead of later inputs. This is only
// safe before any setter or prompt has been attempted.
func (h *handle) requeueBeforeDispatch(j *routeInput, reason string) {
	r := &h.routes
	if !r.preparing(j) {
		return
	}
	if j.op.Intent != "next" || j.op.State != "registered" && j.op.State != "queued" ||
		j.handoffLeader || r.mutating() || h.creation != nil || j.member.Key.ID == "" {
		h.routeNotWritten(j, reason)
		return
	}
	held := r.queue.isHeld(j)
	if !held && !r.queue.reserve(j) {
		h.routeNotWritten(j, reason) // a known not-written reason clients restore
		return
	}
	if j.op.State == "registered" && h.advance(j, "queued", "", "") != nil {
		// Keep the reservation until readback or shutdown.
		h.readFailedTransition(j, readRequeue, reason)
		return
	}
	j.endPreflight()
	r.sending = nil
	if held {
		r.queue.restoreHeld(j)
	} else {
		r.queue.restoreReserved(j)
	}
	// The timer is only a wakeup. A head can run early or be replaced;
	// another input's timer does not give this one retry eligibility.
	if !r.paused && r.preflightRetry == nil {
		p := &preflightRetry{delay: j.preflightBackoff}
		r.preflightRetry = p
		p.backoff(100*time.Millisecond, 10*time.Second)
		j.preflightBackoff = p.delay
	}
	h.publish()
	j.respond(statusOf(j.op), nil)
}

// Losing a binding after the dispatch boundary is never a negative receipt.
func (h *handle) interruptRouteOperations() error {
	defer h.endRouteWork()
	defer h.routes.discardUnacceptedDisplay()
	h.routes.notice = nil
	h.routes.nativeQueue.clear()
	if h.routes.control.phase == controlWithdrawal {
		h.routes.control = routeControl{}
	}
	h.clearRouteSettlement()
	if d := h.routes.acceptedDebt; d != nil && d.mode != awaitLateReceipt {
		d.detach()
		h.retryAccepted()
		if h.routes.acceptedDebt != nil {
			return catalog.ErrUnresolved
		}
	}
	if h.routes.inFlight() {
		h.routes.paused = true
	}
	for turn, ops := range h.routes.turns {
		for _, op := range ops {
			_ = h.writeTerminal(&routeInput{op: op}, "accepted", "", "terminal_unknown")
		}
		delete(h.routes.turns, turn)
	}
	if h.routes.queuedHeadPreparing() {
		// The lost writer was only reading. Preserve the paused head.
		h.requeueBeforeDispatch(h.routes.sending, "writer_closed")
		return nil
	}
	// Only the send handed to the writer can still supply a turn receipt.
	// Fence reconciliation without retaining the input.
	j, w := h.routes.sending, h.routes.writer
	if j != nil && j.dispatch == dispatchAwaitReceipt &&
		w != nil && w.ExecutionPolicy().LateTurnReceipt && w.Source().Epoch == h.routes.epoch {
		h.routes.sending = nil
		e := h.advance(j, "unknown", "", "writer_closed")
		h.routes.acceptedDebt = &acceptedDebt{
			op: j.op, key: j.member.Key, writer: w, epoch: h.routes.epoch,
			lateTurnReceipt: w.ExecutionPolicy().LateTurnReceipt, mode: awaitLateReceipt,
		}
		j.respond(statusOf(j.op), e)
		if e != nil {
			return e
		}
	}
	if h.routes.terminalDebt != nil {
		return catalog.ErrUnresolved
	}
	if j := h.routes.sending; j != nil && j.dispatch != dispatchRedirected {
		j.endPreflight()
		if j.op.State != "send_attempting" {
			// Definite non-delivery before the dispatch permit: delegate
			// terminal persistence (with commit-lost readback and retry debt)
			// to writeTerminal so the actor never wedges with a dead sending.
			e := h.writeTerminal(j, "failed", "", "writer_closed")
			h.routes.sending = nil
			h.routes.queue.releaseHeld(j)
			j.respond(statusOf(j.op), e)
			return e
		}
		e := h.advance(j, "unknown", "", "writer_closed")
		j.respond(statusOf(j.op), e)
		if e != nil {
			return e
		}
		h.routes.sending = nil
		h.routes.queue.releaseHeld(j)
	}
	return nil
}
