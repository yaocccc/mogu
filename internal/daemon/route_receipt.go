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

// PendingOperations is shared with published snapshots. Replace only the
// changed row and never mutate a slice that readers may still hold.
func (h *handle) cacheOperation(o catalog.Operation) proto.OperationStatus {
	h.routes.presentation.refresh()
	status := statusOf(o)
	pending := h.routes.pending
	i := slices.IndexFunc(pending, func(v proto.OperationStatus) bool { return v.OperationID == o.ID })
	switch o.State {
	case "creating", "create_unknown", "registered", "send_attempting", "accepted", "unknown":
		if i < 0 {
			h.routes.pending = append(slices.Clip(pending), status)
		} else if pending[i] != status {
			h.routes.pending = slices.Clone(pending)
			h.routes.pending[i] = status
		}
	default:
		if i >= 0 {
			h.routes.pending = slices.Delete(slices.Clone(pending), i, i+1)
		}
	}
	return status
}

// Receipts can arrive out of order, even after a writer leaves sessions.live.
func (h *handle) recordUserSend(at int64) {
	if at <= h.lastUserAt {
		return
	}
	h.lastUserAt = at
	if !running(h.phase) {
		h.s.notifyIndexedSessions()
	}
}

func (h *handle) notifyOperation(o catalog.Operation) {
	if o.State == "accepted" {
		h.recordUserSend(o.EvidenceAfter)
	} else if terminalOperation(o.State) && (o.Delegated && o.Intent == "next" || h.hidden && h.delegatedBy != "") {
		// A primary dispatch updates lastDispatch. Any settled input, including
		// a direct user turn, can remove an archived child from filtered lists.
		h.s.notifyIndexedSessions()
	}
	status := h.cacheOperation(o)
	h.emit(proto.EventSessionOperationChanged, status)
}
func (h *handle) advance(j *routeInput, to, receipt, reason string) error {
	o, e := h.s.ledger.AdvanceOperation(h.s.ctx, j.op.ID, j.op.State, to, receipt, reason)
	if e == nil {
		j.op = o
		h.notifyOperation(o)
	}
	return e
}

func (h *handle) routeNotWritten(j *routeInput, reason string) {
	h.finishRoute(j, driver.Receipt{State: driver.NotWritten}, reason)
}

func (h *handle) beginRequestDisplay(j *routeInput) {
	h.routes.active, h.routes.activeThinking = j.op.Route, j.op.Thinking
	if j.op.Intent == "next" {
		h.state.Model = session.ModelInfo{}
	}
	if !h.working.Active {
		h.beginWork()
	}
	// Request usage can precede the reply, and native history replaces live IDs.
	if h.working.Active {
		h.working.LineOnly = true
	}
	if early := h.routes.earlyUsage; early != nil && h.hasDisplayRequest(early.Source, early.OperationID) {
		h.applyRequestUsage(early.Usage)
	}
	h.routes.earlyUsage = nil
	h.replayDisplay()
}

// Project the actual registered intent, including on a replay. Public
// submissions and child-to-parent reports keep the public receipt shape.
func submitResult(op catalog.Operation) any {
	if op.Delegated {
		return receiptOf(op)
	}
	return statusOf(op)
}

// Both native submission APIs cross the same actor-owned dispatch boundary.
func (r *routeState) ownsDispatch(j *routeInput, w *execution.Session) bool {
	return r.sending == j && j.dispatch == dispatchAwaitReceipt && r.matchesWriter(w, w.Source().Epoch)
}

// handleRequestStarted separates request-terminal submission waiting from
// long-turn observation. Writing the prompt keeps the ledger at send_attempting
// until the native terminal response arrives on sub.Done.
func (h *handle) handleRequestStarted(j *routeInput, w *execution.Session, sub driver.RequestSubmission, err error) {
	if !h.routes.ownsDispatch(j, w) {
		return
	}
	if err == nil && sub.State == driver.RequestPending && sub.Done != nil {
		j.dispatch = dispatchAwaitRequest
		h.routes.sending = nil
		h.routes.requests = append(h.routes.requests, j)
		h.beginRequestDisplay(j)
		h.publish()
		j.respond(submitResult(j.op), nil)
		h.ops.Go(func() {
			select {
			case out := <-sub.Done: // execution.Session publishes exactly one normalized verdict.
				h.post(func() {
					// Events and Done post independently. Keep the existing slot
					// and cached verdict until the actor has applied that prefix.
					r := &h.routes
					if out.AfterEventSeq > r.requestSeq && r.matchesWriter(w, w.Source().Epoch) && slices.Contains(r.requests, j) {
						j.result = &out
						return
					}
					h.finishRequest(j, w, out)
				})
			case <-h.done:
			case <-h.s.ctx.Done():
			}
		})
		return
	}
	h.routes.earlyUsage = nil
	h.finishBound(j, w, driver.Receipt{State: sub.State.ImmediateDelivery()}, err)
}

// Include metadata and dialog events even when their handlers return early.
// Never wait in the actor: interruption can consume the retained verdict
// directly if the stream is abandoned before reaching the fence.
func (h *handle) appliedRequestEvent(w *execution.Session, seq uint64) {
	r := &h.routes
	if !r.matchesWriter(w, w.Source().Epoch) {
		return
	}
	r.requestSeq = seq
	for i := 0; i < len(r.requests); {
		j := r.requests[i]
		if j.result == nil || j.result.AfterEventSeq > seq {
			i++
			continue
		}
		out := j.result
		j.result = nil
		h.finishRequest(j, w, *out) // removes this slot
	}
}

func (h *handle) finishRequest(j *routeInput, w *execution.Session, out driver.RequestOutcome) {
	beforeStart := j.dispatch == dispatchAwaitReceipt
	r := &h.routes
	idx := slices.Index(r.requests, j)
	if !r.matchesWriter(w, w.Source().Epoch) || (beforeStart && r.sending != j) || (!beforeStart && idx < 0) {
		return
	}
	w.ReleaseRequestOutcome(j.op.ID)
	// EOF may have won the mailbox race. Only an accepted verdict can
	// start a new display here; a failed dispatch leaves the last one alone.
	useDispatchTime := false
	if beforeStart {
		// Keep the dispatch visible to hasDisplayRequest until early usage is applied.
		if out.State == driver.Accepted {
			h.beginRequestDisplay(j)
			if n := h.routes.notice; h.working.Active && n != nil && n.op == j.op.ID && !n.started.IsZero() {
				h.working.Started = n.started
			} else {
				useDispatchTime = h.working.Active
			}
		}
	}
	j.endPreflight()
	if beforeStart {
		r.sending = nil
	} else {
		r.requests = slices.Delete(r.requests, idx, idx+1)
	}
	// A steer still being dispatched may never start. Keep the last
	// RPC's usage, but share its clock until the dispatch resolves.
	if len(r.requests) == 0 {
		if !beforeStart || out.State == driver.Accepted {
			h.applyRequestUsage(out.Usage)
		}
		if r.sending == nil {
			h.endRouteWork()
		}
	}
	h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.TurnEnded, OperationID: j.op.ID, Outcome: out.Outcome})
	switch out.State {
	case driver.NotWritten, driver.Rejected:
		h.routes.discardUnacceptedDisplay()
		if beforeStart { // The caller receives this rejection directly.
			h.dropNotice(j.op.ID)
		}
		_ = h.writeTerminal(j, "failed", "", cmp.Or(out.Reason, "not_accepted"))
	case driver.Accepted:
		if h.file != "" {
			h.s.changed()
			h.requestGit()
		}
		h.routes.history.queue("")
		// Interruption can abandon display events; retain the native final text.
		if n := r.notice; n != nil && n.op == j.op.ID && n.captureOutput && out.FinalText != "" {
			n.setOutput(out.FinalText)
		}
		h.settleDispatch(j, "", out.Outcome)
		if useDispatchTime && j.op.EvidenceAfter > 0 && j.op.EvidenceAfter <= h.working.Ended.UnixMilli() {
			h.working.Started = time.UnixMilli(j.op.EvidenceAfter)
		}
	default:
		h.routes.discardUnacceptedDisplay()
		h.dropNotice(j.op.ID)
		r.verifyIdle = true
		_ = h.writeTerminal(j, "unknown", "", cmp.Or(out.Reason, "delivery_unknown"))
	}
	j.respond(submitResult(j.op), nil)
	h.publish()
	h.drainTailHistory()
}

func terminalOutcome(outcome driver.TurnOutcome) (to, reason string) {
	switch outcome {
	case driver.TurnCompleted:
		return "completed", ""
	case driver.TurnFailed:
		return "failed", "turn_failed"
	case driver.TurnInterrupted:
		return "failed", "interrupted"
	default:
		return "accepted", "terminal_unknown"
	}
}

// A closed writer's callback can only supply evidence for its own send.
// Never attach it to a live turn or repeat the submitter's reply.
func (h *handle) finishBound(j *routeInput, w *execution.Session, r driver.Receipt, err error) {
	if h.routes.ownsDispatch(j, w) {
		reason := ""
		if r.State == driver.NotWritten && errors.Is(err, driver.ErrPreparation) {
			reason = "preparation_failed"
		} else if r.State == driver.NotWritten && errors.Is(err, driver.ErrSettingsUnconfirmed) {
			reason = "settings_unconfirmed"
			// A request can detect drift under the write gate, after its
			// readback already consumed the settings fence.
			if h.creation == nil && w.CanStartRequest() {
				h.invalidateRouteSettings(h.s.index.FenceSettings(h.s.ctx, h.logicalID, j.member.Key))
			}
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
	if r.State == driver.Accepted && r.Disposition != driver.Handled && d.key == w.Source().Key &&
		d.epoch == h.routes.epoch && h.settleEarlyEnd(d, r.TurnID) {
		h.publish()
		return
	}
	h.dropNotice(d.op.ID)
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
	if w := h.routes.writer; w != nil && w.CanStartRequest() {
		w.ReleaseRequestOutcome(j.op.ID)
		// Immediate failure and pre-write rejection have no Done callback.
		if len(h.routes.requests) == 0 {
			h.endRouteWork()
		}
	}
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
		if j.op.Intent == "steer" && j.delegatedAt != 0 {
			// A new parent instruction permits replies, not an automatic
			// wake from the original dispatch.
			h.routes.delegateOrigin = j.delegatedAt
		}
		h.routes.active, h.routes.activeThinking = j.op.Route, j.op.Thinking
		if j.stableTurn != nil && *j.stableTurn == r.TurnID {
			r.MessageID = "" // The same turn's stable cursor supersedes this input hint.
		}
		state = "accepted"
	default:
		h.routes.verifyIdle = true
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
	if e == nil && handled {
		e = h.writeTerminal(j, "completed", "", "")
	} else if e == nil && state == "accepted" {
		if h.acceptLiveTurn(j.op, r) {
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
	if j.wakeAfter != 0 && r.State == driver.Accepted {
		j.respond(acceptedReport{statusOf(j.op)}, e)
	} else {
		j.respond(submitResult(j.op), e)
	}
	h.publish()
	h.drainTailHistory()
}

// Direct and retried ACKs project the same native evidence, but only once
// acceptance is durable and still belongs to the live writer.
func (h *handle) acceptLiveTurn(op catalog.Operation, receipt driver.Receipt) bool {
	if op.Intent == "next" {
		// A reroute reported for the previous turn cannot label this one.
		h.state.Model = session.ModelInfo{}
	}
	// An ACK is only a hint. A stable history cursor may already cover
	// the assistant response, especially after a delayed ledger commit.
	if h.routes.history.next == "" {
		h.readRouteThrough(receipt.MessageID)
	}
	return h.trackAccepted(op, receipt.TurnID)
}

func (h *handle) finishRouteOps(turn string, outcome driver.TurnOutcome) {
	ops := h.routes.turns[turn]
	delete(h.routes.turns, turn)
	if len(h.routes.turns) == 0 {
		h.endRouteWork()
	}
	for _, o := range ops {
		// An unkeyed start during injection can be a new run after the old
		// one settled. Its ACK proves acceptance but not a shared outcome.
		// Native handled acknowledgements never join turns.
		if turn == "" && o.Intent == "steer" {
			_ = h.writeTerminal(&routeInput{op: o}, "accepted", "", "terminal_unknown")
			continue
		}
		h.settleDispatch(&routeInput{op: o}, turn, outcome)
	}
	h.publish()
	h.drainTailHistory()
}

// A known verdict can outlive its writer. Retry from the last persisted
// state without reattaching a live turn or replaying the prompt.
func (h *handle) settleDispatch(j *routeInput, turn string, outcome driver.TurnOutcome) {
	write := func(state, reason string) bool {
		if h.tryTerminal(j, state, turn, reason) != nil {
			h.deferReceipt(j.op.ID, terminalWrite{kind: persistOutcome, op: j.op, receipt: turn, outcome: outcome})
			return false
		}
		// A different durable verdict ends the retry, but cannot authorize
		// reporting the outcome we tried to write.
		if j.op.State == state && j.op.Receipt == turn && !j.op.NotDelivered && (state == "accepted" || j.op.Reason == reason) {
			return true
		}
		h.dropNotice(j.op.ID)
		if j.op.State == "acknowledged" {
			h.reconcileIdleTail() // The pending ACK may have blocked the first probe.
		}
		return false
	}
	if j.op.State != "accepted" {
		if !write("accepted", "") {
			return
		}
		// Only a request supplies its own end instead of a turn event.
		if n := h.routes.notice; turn == "" && n != nil && n.op == j.op.ID {
			n.observe(driver.Event{Kind: driver.TurnEnded, Outcome: outcome})
		}
	}
	if r := &h.routes; j.op.ID == r.stopOperation {
		// Keep the temporary fence until the Stop reply distinguishes an
		// independent interruption from one that could belong to this Stop.
		switch {
		case outcome != driver.TurnInterrupted:
			r.stopOperation = ""
		case r.stopping:
			r.interrupted = true
		default:
			r.stopOperation = ""
			h.stopDelegateWakes()
		}
	}
	to, reason := terminalOutcome(outcome)
	if !j.op.Delegated {
		h.finishNotice(&j.op, turn, outcome)
		_ = h.writeTerminal(j, to, j.op.Receipt, reason)
	} else if write(to, reason) {
		// A parent can see the result only after the terminal receipt.
		h.finishNotice(&j.op, turn, outcome)
	}
}

// A matching keyed end can precede either the ACK or its ledger commit.
// Unkeyed turns still require independent idle proof.
func (h *handle) settleEarlyEnd(d *acceptedDebt, turn string) bool {
	r := &h.routes
	outcome := r.earlyEnd[turn]
	if state, _ := terminalOutcome(outcome); turn == "" || !terminalOperation(state) {
		return false
	}
	delete(r.earlyEnd, turn)
	r.acceptedDebt = nil
	h.settleDispatch(&routeInput{op: d.op}, turn, outcome)
	return true
}

// The pending receipt, not the writer, owns a known delegated result.
func (r *routeState) discardWriterNotice() {
	n := r.notice
	if n == nil {
		return
	}
	d := r.acceptedDebt
	late := d != nil && d.mode == awaitLateReceipt && d.op.ID == n.op && n.ended && n.turn != ""
	rejected := r.terminalDebt != nil && r.terminalDebt.writes[n.op].state == "failed"
	if n.delegatedAt == 0 || !late && !rejected && !r.terminalDebt.pending(n.op, persistOutcome) {
		r.notice = nil
	}
}

// Losing a binding after the dispatch boundary is never a negative receipt.
func (h *handle) interruptRouteOperations() error {
	defer h.endRouteWork()
	defer h.routes.discardWriterNotice()
	defer h.routes.discardUnacceptedDisplay()
	// EOF can overtake either terminal callback. Correlate each RPC result
	// independently before dropping the binding.
	if w := h.routes.writer; w != nil && w.CanStartRequest() {
		for len(h.routes.requests) != 0 {
			j := h.routes.requests[0]
			out, ok := w.InterruptRequest(j.op.ID)
			if !ok {
				out = driver.RequestOutcome{State: driver.Unknown, Reason: "writer_closed"}
			}
			h.finishRequest(j, w, out)
		}
		if j := h.routes.sending; j != nil && h.routes.ownsDispatch(j, w) {
			if out, ok := w.InterruptRequest(j.op.ID); ok {
				switch out.State {
				case driver.Unknown:
					w.ReleaseRequestOutcome(j.op.ID)
				case driver.NotWritten:
					h.finishBound(j, w, driver.Receipt{State: out.State}, out.Err)
				default:
					h.finishRequest(j, w, out)
				}
			}
		}
		h.routes.earlyUsage = nil
	}
	r := &h.routes
	r.settle = nil
	// A detached ACK can keep failing after EOF. It must not keep the
	// writer's previously accepted turns alive.
	for turn, ops := range r.turns {
		for _, op := range ops {
			_ = h.writeTerminal(&routeInput{op: op}, "accepted", op.Receipt, "terminal_unknown")
		}
		delete(r.turns, turn)
	}
	if d := r.acceptedDebt; d != nil && d.mode != awaitLateReceipt {
		turn := d.receipt.TurnID
		if !r.acceptedFor(r.writer, turn) || !h.settleEarlyEnd(d, turn) {
			d.detach()
			h.retryAccepted()
			if r.acceptedDebt != nil {
				return catalog.ErrUnresolved
			}
		}
	}
	// Only this send's permit or interrupted receipt owns its retry.
	// An earlier request's terminal debt must not strand the pending reply.
	if j := r.sending; j != nil && j.dispatch != dispatchInterrupted && !r.terminalDebt.pending(j.op.ID, readPermit) {
		j.endPreflight()
		var err error
		if j.op.State != "send_attempting" {
			err = h.writeTerminal(j, "failed", "", "writer_closed")
			r.sending = nil // Definite non-delivery; any retry owns only metadata.
		} else {
			err = h.tryTerminal(j, "unknown", "", "writer_closed")
			w := r.writer
			late := j.dispatch == dispatchAwaitReceipt && w != nil &&
				w.ExecutionPolicy().LateTurnReceipt && w.Source().Epoch == r.epoch
			if late {
				// Fence reconciliation until the late ACK even if the write failed.
				r.acceptedDebt = &acceptedDebt{
					op: j.op, key: j.member.Key, writer: w, epoch: r.epoch,
					lateTurnReceipt: true, mode: awaitLateReceipt,
				}
			}
			if err == nil || late {
				r.sending = nil
			} else {
				// Keep the actor's admission fence until the durable verdict,
				// not the input or authority to process a late send callback.
				j.dispatch = dispatchInterrupted
				h.deferReceipt(j.op.ID, terminalWrite{kind: persistInterrupted})
			}
		}
		j.respond(submitResult(j.op), err)
		if err != nil {
			return err
		}
	}
	if r.terminalDebt != nil {
		return catalog.ErrUnresolved
	}
	return nil
}
