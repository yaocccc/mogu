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
	case "creating", "create_unknown", "registered", "send_attempting", "accepted", "unknown":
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
	}
	h.cacheOperation(o)
	h.emitOperation(statusOf(o))
}

func (h *handle) advance(j *routeInput, to, receipt, reason string) error {
	// Remember the native observation before SQL: a readback or retry has
	// no dispatch context. Unknown alone is never evidence of writer loss.
	r := &h.routes
	if to == "unknown" && j.op.Intent == "next" && j.dispatch == dispatchAwaitReceipt && j.inbox != catalog.InboxLost && !r.stopping && !r.closing() {
		if _, ended := r.earlyEnd[""]; !ended {
			r.interrupted = j.op.ID
		}
	}
	o, changed, err := h.s.ledger.AdvanceSubmission(h.s.ctx, j.op.ID, j.op.State, to, receipt, reason, j.inbox)
	if err == nil {
		if changed {
			h.s.refreshInbox(o.LogicalID)
		}
		j.op = o
		h.notifyOperation(o)
	}
	return err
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

// handleRequestStarted separates request-terminal submission waiting from
// long-turn observation. Writing the prompt keeps the ledger at send_attempting
// until the native terminal response arrives on sub.Done.
func (h *handle) handleRequestStarted(j *routeInput, w *execution.Session, sub driver.RequestSubmission, err error) {
	if h.routes.sending != j || j.dispatch != dispatchAwaitReceipt || h.routes.writer != w || h.routes.epoch != w.Source().Epoch {
		return
	}
	if err == nil && sub.State == driver.RequestPending && sub.Done != nil {
		j.dispatch = dispatchAwaitRequest
		j.v = proto.SubmitParams{} // Only native receipt metadata is needed after the write.
		h.routes.sending = nil
		h.routes.requests = append(h.routes.requests, j)
		h.beginRequestDisplay(j)
		h.publish()
		j.respond(statusOf(j.op), nil)
		h.ops.Go(func() {
			select {
			case out := <-sub.Done: // execution.Session publishes exactly one normalized verdict.
				h.post(func() {
					// A native EOF can arrive on Done before the ordered
					// event reader. Forced interruption also synthesizes
					// writer_closed, but is not an observed process exit.
					r := &h.routes
					if out.Reason == "writer_closed" && r.writer == w && !r.stopping && !r.closing() && h.s.ctx.Err() == nil {
						j.inbox = catalog.InboxLost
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

func (h *handle) finishRequest(j *routeInput, w *execution.Session, out driver.RequestOutcome) {
	beforeStart := j.dispatch == dispatchAwaitReceipt
	r := &h.routes
	idx := slices.Index(r.requests, j)
	if r.writer != w || r.epoch != w.Source().Epoch || (beforeStart && r.sending != j) || (!beforeStart && idx < 0) {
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
		h.dropNotice(j.op.ID)
		_ = h.writeTerminal(j, "failed", "", cmp.Or(out.Reason, "not_accepted"))
	case driver.Accepted:
		if h.file != "" {
			h.s.changed()
			h.requestGit()
		}
		h.routes.history.queue("")
		h.recordRequestOutcome(j, out.Outcome)
		if useDispatchTime && j.op.EvidenceAfter > 0 && j.op.EvidenceAfter <= h.working.Ended.UnixMilli() {
			h.working.Started = time.UnixMilli(j.op.EvidenceAfter)
		}
	default:
		h.routes.discardUnacceptedDisplay()
		h.dropNotice(j.op.ID)
		_ = h.writeTerminal(j, "unknown", "", cmp.Or(out.Reason, "delivery_unknown"))
	}
	j.respond(statusOf(j.op), nil)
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

// Terminal requests can overlap. Preserve independent verdicts on receipt
// commit failure rather than overwriting a single writer-level ACK.
func (h *handle) recordRequestOutcome(j *routeInput, outcome driver.TurnOutcome) {
	j.inbox = catalog.InboxRequest
	if h.writeTerminal(j, "accepted", "", "") != nil {
		h.deferReceipt(j.op.ID, terminalWrite{kind: persistRequest, op: j.op, outcome: outcome})
		return
	}
	if j.op.State != "accepted" {
		return
	}
	if n := h.routes.notice; n != nil && n.op == j.op.ID {
		n.observe(driver.Event{Kind: driver.TurnEnded, Outcome: outcome})
	}
	h.finishNotice(j.op.ID, "", outcome)
	to, reason := terminalOutcome(outcome)
	_ = h.writeTerminal(j, to, "", reason)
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
		h.routes.active, h.routes.activeThinking = j.op.Route, j.op.Thinking
		state = "accepted"
	}
	var e error
	if state == "accepted" {
		if handled {
			j.inbox = catalog.InboxHandled
		}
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
	h.drainTailHistory()
}
func (h *handle) finishRouteOps(turn string, outcome driver.TurnOutcome) {
	ops := h.routes.turns[turn]
	delete(h.routes.turns, turn)
	if len(h.routes.turns) == 0 {
		h.endRouteWork()
	}
	to, reason := terminalOutcome(outcome)
	for _, o := range ops {
		// An unkeyed start during injection can be a new run after the old
		// one settled. Its ACK proves acceptance but not a shared outcome.
		// Native handled acknowledgements never join turns.
		if turn == "" && o.Intent == "steer" {
			_ = h.writeTerminal(&routeInput{op: o}, "accepted", "", "terminal_unknown")
			continue
		}
		h.finishNotice(o.ID, turn, outcome)
		_ = h.writeTerminal(&routeInput{op: o}, to, o.Receipt, reason)
	}
	h.publish()
	h.drainTailHistory()
}

// A native ACK can precede its SQL commit. Only a live primary
// without a matching early end can own a subsequent writer exit.
func (r *routeState) pendingExitOwner() *acceptedDebt {
	d := r.acceptedDebt
	if d == nil || d.op.Intent != "next" || !r.acceptedFor(r.writer, d.receipt.TurnID) {
		return nil
	}
	if _, ended := r.earlyEnd[d.receipt.TurnID]; ended {
		return nil
	}
	return d
}

func (h *handle) writerLost() {
	r := &h.routes
	interrupted := r.interrupted
	r.interrupted = ""
	if r.stopping || r.closing() || r.settle != nil || h.s.ctx.Err() != nil {
		return
	}
	// Before acceptance the dispatch is still owned by sending. Commit
	// the loss atomically with unknown/writer_closed, not on observation:
	// a successful request outcome may already be racing this callback.
	if j := r.sending; j != nil && j.dispatch == dispatchAwaitReceipt && (j.op.Intent == "next" || r.writer != nil && r.writer.CanStartRequest()) {
		// Only a start/end pair for this pending unkeyed dispatch can
		// settle it before the ACK. Keyed ends still need a matching ACK.
		if _, ended := r.earlyEnd[""]; !ended {
			j.inbox = catalog.InboxLost
		}
	}
	for _, j := range r.requests {
		j.inbox = catalog.InboxLost
	}
	if d := r.pendingExitOwner(); d != nil {
		d.inbox = catalog.InboxLost
	}
	if len(r.requests) == 0 {
		if id := r.runningInput(); id != "" {
			h.interruptTurns(id)
		} else if interrupted != "" {
			h.recordWriterExit(interrupted)
		}
	}
}

func (h *handle) recordWriterExit(id string) {
	// If the interrupted ACK is still pending, it hasn't claimed the
	// Inbox slot yet. Carry the exit on its existing receipt retry.
	if d := h.routes.acceptedDebt; d != nil && d.mode == lostReceipt && d.op.ID == id {
		d.inbox = catalog.InboxLost
		return
	}
	// A binding error or unknown receipt may have already ended the
	// operation. Never replace an outstanding verdict with marker debt.
	if batch := h.routes.terminalDebt; batch != nil {
		if d, ok := batch.writes[id]; ok {
			d.exitAfter = true
			batch.writes[id] = d
			return
		}
	}
	if err := h.s.index.InboxExit(h.s.ctx, h.logicalID, id); err == nil {
		h.s.refreshInbox(h.logicalID)
	} else if !errors.Is(err, catalog.ErrConflict) {
		h.deferReceipt(id, terminalWrite{kind: persistExit})
	}
}

// Only the active primary owns the exit. Persist it in the same
// transaction (and retry) as the terminal-unknown receipt.
func (h *handle) interruptTurns(exitOwner string) {
	for turn, ops := range h.routes.turns {
		for _, op := range ops {
			j := routeInput{op: op}
			if op.ID == exitOwner {
				j.inbox = catalog.InboxLost
			}
			_ = h.writeTerminal(&j, "accepted", "", "terminal_unknown")
		}
		delete(h.routes.turns, turn)
	}
}

// Losing a binding after the dispatch boundary is never a negative receipt.
func (h *handle) interruptRouteOperations() error {
	defer h.endRouteWork()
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
		if j := h.routes.sending; j != nil && j.dispatch == dispatchAwaitReceipt {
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
	h.routes.notice = nil
	h.routes.settle = nil
	if d := h.routes.acceptedDebt; d != nil && d.mode != awaitLateReceipt {
		d.detach()
		h.retryAccepted()
		if h.routes.acceptedDebt != nil {
			return catalog.ErrUnresolved
		}
	}
	h.interruptTurns("")
	// Only the send handed to the writer can still supply a turn receipt.
	// Fence reconciliation without retaining the input.
	j, w := h.routes.sending, h.routes.writer
	if j != nil && j.dispatch == dispatchAwaitReceipt &&
		w != nil && w.ExecutionPolicy().LateTurnReceipt && w.Source().Epoch == h.routes.epoch {
		h.routes.sending = nil
		e := h.advance(j, "unknown", "", "writer_closed")
		h.routes.acceptedDebt = &acceptedDebt{
			op: j.op, key: j.member.Key, writer: w, epoch: h.routes.epoch,
			lateTurnReceipt: w.ExecutionPolicy().LateTurnReceipt, mode: awaitLateReceipt, inbox: j.inbox,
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
			j.respond(statusOf(j.op), e)
			return e
		}
		e := h.advance(j, "unknown", "", "writer_closed")
		j.respond(statusOf(j.op), e)
		if e != nil {
			return e
		}
		h.routes.sending = nil
	}
	return nil
}
