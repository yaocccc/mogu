package daemon

import (
	"cmp"
	"errors"
	"slices"
	"sync"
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
func (h *handle) forgetPending(ops ...catalog.Operation) {
	h.routes.pending = slices.DeleteFunc(slices.Clone(h.routes.pending), func(o proto.OperationStatus) bool {
		for i := range ops {
			if ops[i].ID == o.OperationID {
				return true
			}
		}
		return false
	})
}

func (h *handle) emitOperation(status proto.OperationStatus) {
	var msg outgoing
	for p := range h.subs {
		if msg.data == nil {
			msg = event(proto.EventSessionOperationChanged, status)
		}
		p.send(msg)
	}
}

func (h *handle) notifyOperation(o catalog.Operation) {
	h.cacheOperation(o)
	h.emitOperation(statusOf(o))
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
		if o.State == "cancelled" && j.sender != nil {
			if _, subscribed := h.subs[j.sender]; !subscribed {
				j.sender.send(event(proto.EventSessionOperationChanged, statusOf(o)))
			}
		}
	}
	return e
}

func (h *handle) routeNotWritten(j *routeInput, reason string) {
	h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, reason)
}

type requestResult struct {
	done     <-chan driver.RequestOutcome
	recorded chan struct{}
	mu       sync.Mutex
	ready    bool
	out      driver.RequestOutcome
}

func (r *requestResult) store(out driver.RequestOutcome) {
	r.mu.Lock()
	if !r.ready {
		r.out, r.ready = out, true
	}
	r.mu.Unlock()
}

func (r *requestResult) tryTake() (driver.RequestOutcome, bool) {
	if r == nil {
		return driver.RequestOutcome{}, false
	}
	r.mu.Lock()
	if r.ready {
		out := r.out
		r.mu.Unlock()
		return out, true
	}
	r.mu.Unlock()
	select {
	case out, ok := <-r.done:
		if ok {
			r.store(out)
			return out, true
		}
		<-r.recorded
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.out, r.ready
	default:
		return driver.RequestOutcome{}, false
	}
}

// handleRequestStarted separates request-terminal submission waiting from
// long-turn observation. Writing the prompt keeps the ledger at send_attempting
// until the native terminal response arrives on sub.Done.
func (h *handle) handleRequestStarted(j *routeInput, w *execution.Session, sub driver.RequestSubmission, err error) {
	if h.routes.sending != j || j.dispatch != dispatchAwaitReceipt || h.routes.writer != w || h.routes.epoch != w.Source().Epoch {
		return
	}
	if err == nil && sub.State == driver.RequestPending && sub.Done != nil {
		j.dispatch = dispatchAwaitRequest
		h.routes.active, h.routes.activeThinking = j.op.Route, j.op.Thinking
		if j.op.Intent == "next" {
			h.state.Model = session.ModelInfo{}
		}
		h.beginRequestWork()
		h.replayDisplay()
		h.publish()
		j.respond(statusOf(j.op), nil)
		rr := &requestResult{done: sub.Done, recorded: make(chan struct{})}
		j.reqResult = rr
		h.ops.Go(func() {
			select {
			case out, ok := <-sub.Done:
				if ok {
					rr.store(out)
				}
				close(rr.recorded)
				if got, ready := rr.tryTake(); ready {
					out = got
				} else {
					out = driver.RequestOutcome{State: driver.Unknown, Err: driver.ErrDeliveryUnknown}
				}
				h.post(func() { h.finishRequest(j, w, out) })
			case <-h.done:
				close(rr.recorded)
			case <-h.s.ctx.Done():
				close(rr.recorded)
			}
		})
		return
	}
	var state driver.Delivery
	switch sub.State {
	case driver.RequestNotWritten:
		state = driver.NotWritten
	case driver.RequestRejected:
		state = driver.Rejected
	default:
		state = driver.Unknown
	}
	h.finishBound(j, w, driver.Receipt{State: state}, err)
}

func (h *handle) finishRequest(j *routeInput, w *execution.Session, out driver.RequestOutcome) {
	if h.routes.sending != j || j.dispatch != dispatchAwaitRequest || h.routes.writer != w || h.routes.epoch != w.Source().Epoch {
		return
	}
	j.endPreflight()
	h.routes.sending = nil
	h.routes.queue.releaseHeld(j)
	h.endRouteWork()
	h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.TurnEnded, OperationID: j.op.ID, Outcome: out.Outcome})
	if out.Through != "" {
		h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.HistoryStable, OperationID: j.op.ID, ItemID: out.Through})
	}
	switch out.State {
	case driver.NotWritten, driver.Rejected:
		h.routes.discardUnacceptedDisplay()
		h.dropNotice(j.op.ID)
		h.routes.paused = true
		_ = h.writeTerminal(j, "failed", "", cmp.Or(out.Reason, "not_accepted"))
	case driver.Accepted:
		if h.file != "" {
			h.s.changed()
			h.requestGit()
		}
		if err := h.advance(j, "accepted", "", ""); err != nil {
			outcome := out.Outcome
			h.routes.acceptedDebt = &acceptedDebt{
				op: j.op, key: j.member.Key, writer: w, epoch: h.routes.epoch,
				mode: liveReceipt, receipt: driver.Receipt{State: driver.Accepted, Disposition: driver.Started},
				requestOutcome: &outcome,
				retryBackoff:   retryBackoff{retry: time.After(time.Second)},
			}
			h.routes.paused = true
			if out.Through != "" {
				h.readRouteThrough(out.Through)
			} else {
				h.readRouteTail(j.op.ID)
			}
			h.publish()
			return
		}
		h.finishRequestAccepted(j, out.Outcome)
		h.publish()
		h.pumpRoute()
		if out.Through != "" {
			h.readRouteThrough(out.Through)
		} else {
			h.readRouteTail(j.op.ID)
		}
		return
	default:
		h.routes.discardUnacceptedDisplay()
		h.dropNotice(j.op.ID)
		h.routes.paused = true
		_ = h.writeTerminal(j, "unknown", "", cmp.Or(out.Reason, "delivery_unknown"))
	}
	h.publish()
	h.pumpRoute()
}

func terminalOutcome(outcome driver.TurnOutcome) (to, reason string, pause bool) {
	switch outcome {
	case driver.TurnCompleted:
		return "completed", "", false
	case driver.TurnFailed:
		return "failed", "turn_failed", true
	case driver.TurnInterrupted:
		return "failed", "interrupted", true
	default:
		return "accepted", "terminal_unknown", true
	}
}

func (h *handle) finishRequestAccepted(j *routeInput, outcome driver.TurnOutcome) {
	if n := h.routes.notice; n != nil && n.op == j.op.ID {
		n.observe(driver.Event{Kind: driver.TurnEnded, Outcome: outcome})
	}
	h.finishNotice(j.op.ID, "", outcome)
	to, reason, pause := terminalOutcome(outcome)
	if pause {
		h.routes.paused = true
	}
	if h.writeTerminal(j, to, "", reason) != nil {
		h.routes.paused = true
	}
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
func (h *handle) finishRouteOps(turn string, outcome driver.TurnOutcome) {
	ops := h.routes.turns[turn]
	delete(h.routes.turns, turn)
	if len(h.routes.turns) == 0 {
		h.endRouteWork()
	}
	to, reason, pause := terminalOutcome(outcome)
	if pause {
		h.routes.paused = true
	}
	for _, o := range ops {
		h.finishNotice(o.ID, turn, outcome)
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
		r.mutating() || h.creation != nil || j.member.Key.ID == "" {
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
	h.routes.settle = nil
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
	// Preserve an already-delivered RequestRunner terminal verdict instead of
	// overwriting it with unknown/writer_closed when EOF follows closely behind.
	if j, w := h.routes.sending, h.routes.writer; j != nil && j.dispatch == dispatchAwaitRequest && w != nil {
		if out, ok := j.reqResult.tryTake(); ok && out.State != driver.Unknown {
			h.finishRequest(j, w, out)
		}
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
	if j := h.routes.sending; j != nil {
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
