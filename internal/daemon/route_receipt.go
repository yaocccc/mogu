package daemon

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"slices"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
)

func (h *handle) cacheOperation(o catalog.Operation) {
	h.routes.deliveryChecked = false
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
	if h.routes.sending == j && h.routes.writer == w && h.routes.epoch == w.Source().Epoch {
		reason := ""
		if r.State == driver.NotWritten && errors.Is(err, driver.ErrPreparation) {
			reason = "preparation_failed"
		}
		h.finishRoute(j, r, reason)
		return
	}
	d := h.routes.acceptedDebt
	if d == nil || !d.waiting || d.op.ID != j.op.ID || d.writer != w || d.epoch != w.Source().Epoch {
		return
	}
	if r.State == driver.Accepted && r.TurnID != "" {
		d.waiting, d.writer, d.receipt = false, nil, r
		h.retryAccepted()
		return
	}
	h.routes.acceptedDebt = nil
	if d.op.State == "send_attempting" { // writer_closed itself failed to persist
		_ = h.writeTerminal(j, "unknown", "", "writer_closed")
	}
	h.reconcilePiTail()
	h.publish()
}

// finishRoute translates the native send result into an operation receipt.
func (h *handle) finishRoute(j *routeInput, r driver.Receipt, reason string) {
	if h.routes.sending != j {
		return
	}
	h.routes.sending = nil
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
			maputil.Put(&h.routes.piQueued, j.op.ID, sha256.Sum256([]byte(j.v.Text)))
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
		h.routes.acceptedDebt = &acceptedDebt{
			op: j.op, key: j.member.Key, writer: h.routes.writer, epoch: h.routes.epoch,
			receipt: r, retry: time.After(time.Second),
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
		if h.usesController() {
			if j.op.Intent == "next" {
				// A turn ACK does not attest the effective model. A reroute
				// reported for the previous turn cannot label this one.
				h.state.Model = session.ModelInfo{}
			}
			h.readRouteThrough(r.MessageID)
		}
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
func (h *handle) finishTurn(turn string, ok bool) {
	ops := h.routes.turns[turn]
	if len(ops) == 0 {
		return
	}
	h.finishRouteOps(turn, ok, ops, nil)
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
		delete(h.routes.piQueued, o.ID)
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

// A settled event is a reason to check for idle, not proof of idle. Keep
// its identity across a late abort ACK or a temporarily busy activity bridge.
type piSettlement struct {
	client                *rpc.Client
	failed, queueOnly     bool
	retainedQueue         bool
	probing, waitingLocal bool
	delay                 time.Duration
	retry                 <-chan time.Time
}

func (p *piSettlement) retryChan() <-chan time.Time {
	if p == nil {
		return nil
	}
	return p.retry
}

func (p *piSettlement) stopped() bool { return p != nil && p.failed }

func (h *handle) clearPiSettlement() {
	h.routes.piSettlement = nil
}

func (h *handle) deferPiSettlement(p *piSettlement, local bool) {
	p.waitingLocal = local
	p.delay = min(max(100*time.Millisecond, p.delay*2), 10*time.Second)
	p.retry = time.After(p.delay)
}

func (h *handle) checkPiSettlement() {
	p := h.routes.piSettlement
	if p == nil || p.probing {
		return
	}
	p.retry = nil
	// If the waiting input was cancelled or paused, its preflight won't
	// refresh the display on our behalf.
	if h.refreshAgain && h.refreshing == 0 && !h.runActive() && (len(h.routes.queue) == 0 || h.routes.paused) {
		h.requestRefresh(nil)
	}
	if p.client != h.client || h.client == nil || h.routes.acceptedDebt == nil && !h.routes.hasWork() && h.routes.notice == nil {
		h.clearPiSettlement()
		return
	}
	if h.routes.awaitingReceipt() || h.pendingRun || h.state.Busy || len(h.state.Steering)+len(h.state.FollowUp) > 0 {
		h.deferPiSettlement(p, true)
		return
	}
	p.probing, p.waitingLocal = true, false
	h.ops.Go(func() {
		ok, err := h.confirmIdle(p.client)
		h.post(func() {
			if h.routes.piSettlement != p || h.client != p.client {
				return
			}
			p.probing = false
			if !ok || err != nil {
				h.deferPiSettlement(p, false)
				return
			}
			idle := !h.busy() && h.drainBeforeStop()
			if h.routes.piSettlement != p {
				return
			}
			if !idle || h.routes.awaitingReceipt() {
				h.deferPiSettlement(p, true)
				return
			}
			h.clearPiSettlement()
			if !p.queueOnly {
				for prior := h.routes.settle; prior != nil && prior.w == nil; prior = prior.next {
					h.routes.settle = prior.next
					h.finishSettlement(prior)
				}
				h.finishTurn("", !p.failed)
			}
			h.pumpRoute()
		})
	})
}

// Losing a binding after the dispatch boundary is never a negative receipt.
func (h *handle) interruptRouteOperations() error {
	defer h.endRouteWork()
	defer h.routes.discardUnacceptedDisplay()
	h.routes.notice = nil
	h.routes.piQueued = nil
	h.routes.withdrawal = nil
	h.clearRouteSettlement()
	if d := h.routes.acceptedDebt; d != nil && !d.waiting {
		d.lost = true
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
	// Only writeBound sets admitted, after send_attempting. A Codex result is
	// still due: fence release-time reconciliation without retaining the input.
	j, w := h.routes.sending, h.routes.writer
	if j != nil && j.admitted != nil && !j.redirected &&
		w != nil && w.Source().Key.Kind == "codex" && w.Source().Epoch == h.routes.epoch {
		h.routes.sending = nil
		e := h.advance(j, "unknown", "", "writer_closed")
		h.routes.acceptedDebt = &acceptedDebt{op: j.op, key: j.member.Key, writer: w, epoch: h.routes.epoch, lost: true, waiting: true}
		j.respond(statusOf(j.op), e)
		if e != nil {
			return e
		}
	}
	if h.routes.terminalDebt != nil {
		return catalog.ErrUnresolved
	}
	if j := h.routes.sending; j != nil && !j.redirected {
		to := "failed"
		if j.op.State == "send_attempting" {
			to = "unknown"
		}
		e := h.advance(j, to, "", "writer_closed")
		j.respond(statusOf(j.op), e)
		if e != nil {
			return e
		}
		h.routes.sending = nil
	}
	return nil
}
