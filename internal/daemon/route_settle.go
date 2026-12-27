package daemon

import (
	"context"
	"slices"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/maputil"
)

// Durable write boundaries for routed submissions, and the tail check before
// a close, a resume or a handoff. Production always uses the same catalog as
// discovery and reads. Tests decorate these calls, not the SQLite
// transactions or their outcomes.
type routeLedger interface {
	AdvanceSubmission(context.Context, string, string, string, string, string, catalog.InboxDisposition) (catalog.Operation, bool, error)
	RegisterOperation(context.Context, catalog.Operation, []byte) (catalog.Operation, bool, error)
	CheckTail(context.Context, string) error
}

type terminalKind uint8

const (
	persistTerminal terminalKind = iota
	readPermit                   // failed send_attempting CAS with uncertain outcome
	persistRequest               // acceptance preceding a known terminal request verdict
	persistExit                  // EOF after the operation was already interrupted
)

// Terminal evidence is independent of the native writer. Only retry the CAS,
// never the input, and keep each failed operation even if its turn is gone.
type terminalWrite struct {
	kind                   terminalKind
	op                     catalog.Operation
	outcome                driver.TurnOutcome
	state, receipt, reason string
	inbox                  catalog.InboxDisposition
	exitAfter              bool
}

// After a lost commit response the row is authoritative but the caller
// no longer has the transaction's Inbox change flag.
func (h *handle) receiptReadback(j *routeInput, row catalog.Operation) {
	h.s.refreshInbox(row.LogicalID)
	j.op = row
	h.notifyOperation(row)
}

func (h *handle) writeTerminal(j *routeInput, state, receipt, reason string) error {
	err := h.advance(j, state, receipt, reason)
	if err == nil {
		return nil
	}
	row, e := h.s.index.Operation(h.s.ctx, j.op.ID)
	if e == nil && (terminalOperation(row.State) || row.State == state && row.Reason == reason) {
		h.receiptReadback(j, row)
		return nil
	}
	h.deferReceipt(j.op.ID, terminalWrite{kind: persistTerminal, op: j.op, inbox: j.inbox, state: state, receipt: receipt, reason: reason})
	return err
}

type retryBackoff struct {
	delay time.Duration
	retry <-chan time.Time
}

func (b *retryBackoff) retryChan() <-chan time.Time {
	if b == nil {
		return nil
	}
	return b.retry
}

func (b *retryBackoff) backoff(base, limit time.Duration) {
	b.delay = min(max(base, b.delay*2), limit)
	b.retry = time.After(b.delay)
}

// All outstanding writes share one retry. Drop the batch with its last
// entry, before a readback can publish or defer the same operation again.
type terminalDebt struct {
	writes map[string]terminalWrite
	retryBackoff
}

func (d *terminalDebt) reading(id string) bool {
	if d == nil {
		return false
	}
	w, ok := d.writes[id]
	return ok && w.kind == readPermit
}

func (d *terminalDebt) retryChan() <-chan time.Time {
	if d == nil {
		return nil
	}
	return d.retry
}

func (h *handle) deferReceipt(id string, d terminalWrite) {
	r := &h.routes
	if r.terminalDebt == nil {
		r.terminalDebt = &terminalDebt{writes: make(map[string]terminalWrite)}
	}
	r.terminalDebt.writes[id] = d
	if r.terminalDebt.retry == nil {
		r.terminalDebt.retry = time.After(time.Second)
	}
}

func (r *routeState) removeTerminal(id string) {
	delete(r.terminalDebt.writes, id)
	if len(r.terminalDebt.writes) == 0 {
		r.terminalDebt = nil
	}
}

func (h *handle) retryTerminal() {
	batch := h.routes.terminalDebt
	if batch == nil {
		return
	}
	batch.retry = nil
	for id, d := range batch.writes {
		switch d.kind {
		case persistRequest:
			h.routes.removeTerminal(id)
			h.recordRequestOutcome(&routeInput{op: d.op}, d.outcome)
		case readPermit:
			h.routes.removeTerminal(id)
			if j := h.routes.sending; j != nil && j.op.ID == id {
				h.readFailedTransition(j)
			}
		case persistExit:
			h.routes.removeTerminal(id)
			h.recordWriterExit(id)
		case persistTerminal:
			if h.writeTerminal(&routeInput{op: d.op, inbox: d.inbox}, d.state, d.receipt, d.reason) == nil {
				h.routes.removeTerminal(id)
			}
			if d.exitAfter {
				h.recordWriterExit(id)
			}
		}
	}
	h.publish()
	h.drainTailHistory()
}

func terminalOperation(state string) bool {
	return state == "completed" || state == "failed" || state == "acknowledged"
}

type receiptMode uint8

const (
	liveReceipt      receiptMode = iota // ACK received, not yet persisted
	awaitLateReceipt                    // interrupted; only a matching late ACK can supply a receipt
	lostReceipt                         // retry the ACK without attaching it to a live turn
)

// Retain metadata only. A failed SQL write is not a negative native ACK.
type acceptedDebt struct {
	op              catalog.Operation
	key             driver.NativeKey
	writer          *execution.Session
	epoch           uint64
	receipt         driver.Receipt
	inbox           catalog.InboxDisposition
	lateTurnReceipt bool // survives writer detachment before a receipt retry
	mode            receiptMode
	retryBackoff
}

func (d *acceptedDebt) detach() {
	if d.mode == liveReceipt {
		d.mode = lostReceipt
	}
}

func (d *acceptedDebt) retryChan() <-chan time.Time {
	if d == nil {
		return nil
	}
	return d.retry
}

// Evidence arriving between the native ACK and the receipt commit belongs
// only to the writer and turn that supplied that ACK.
func (r *routeState) acceptedFor(w *execution.Session, turn string) bool {
	d := r.acceptedDebt
	if d == nil || d.mode != liveReceipt || w == nil || d.writer != w || r.writer != w || d.epoch != r.epoch {
		return false
	}
	src := w.Source()
	return d.epoch == src.Epoch && d.key == src.Key && d.receipt.State == driver.Accepted &&
		d.receipt.TurnID == turn && d.receipt.Disposition != driver.Handled
}

func (h *handle) retryAccepted() {
	d := h.routes.acceptedDebt
	if d == nil {
		return
	}
	d.retry = nil
	if d.mode == awaitLateReceipt {
		return
	}
	j := routeInput{op: d.op, inbox: d.inbox}
	if j.op.State != "accepted" {
		reason := ""
		if d.mode == lostReceipt && d.lateTurnReceipt {
			reason = "terminal_unknown"
		}
		if d.receipt.Disposition == driver.Handled {
			j.inbox = catalog.InboxHandled
		}
		if err := h.advance(&j, "accepted", d.receipt.TurnID, reason); err != nil {
			row, e := h.s.index.Operation(h.s.ctx, j.op.ID)
			if e == nil && terminalOperation(row.State) {
				h.receiptReadback(&j, row)
				h.routes.acceptedDebt = nil
				h.reconcileIdleTail()
				h.publish()
				return
			}
			if e != nil || row.State != "accepted" || row.Receipt != d.receipt.TurnID {
				d.backoff(time.Second, 10*time.Second)
				return
			}
			// If the ACK committed before EOF, carry the loss into the
			// terminal_unknown transition below, not a separate write.
			h.receiptReadback(&j, row)
		}
		d.op = j.op
	}
	// A saved early end can now check idle immediately.
	h.routes.acceptedDebt = nil
	if d.receipt.Disposition == driver.Handled {
		_ = h.writeTerminal(&j, "completed", "", "")
	} else if d.mode == lostReceipt || d.epoch != h.routes.epoch || h.routes.writer != d.writer || d.writer != nil && d.writer.Source().Key != d.key {
		if j.op.Reason != "terminal_unknown" {
			_ = h.writeTerminal(&j, "accepted", "", "terminal_unknown")
		}
	} else {
		h.trackAccepted(j.op, d.receipt.TurnID)
	}
	h.reconcileIdleTail()
	h.publish()
}

// A retry of the accepted receipt joins the same turn as a direct ACK.
// Report an early terminal event so a synchronous submit can reread its receipt.
func (h *handle) trackAccepted(op catalog.Operation, turn string) bool {
	r := &h.routes
	maputil.Put(&r.turns, turn, append(r.turns[turn], op))
	h.beginRouteWork(turn)
	if turn != "" && r.writer != nil {
		h.acceptTurnUser(op, turn)
	}
	h.replayDisplay()
	outcome, seen := r.earlyEnd[turn]
	if seen {
		delete(r.earlyEnd, turn)
		h.settleRouteTurn(r.writer, turn, outcome)
	}
	return seen
}

// Terminal evidence can precede idle and receipt persistence.
func (r *routeState) endedOperation(id string) bool {
	return r.settle != nil && r.settle.operation == id
}

func (h *handle) currentRouteOperation(id string) bool {
	if h.routes.endedOperation(id) {
		return false
	}
	if j := h.routes.sending; j != nil && j.op.ID == id {
		return true
	}
	if h.routes.hasRequest(id) {
		return true
	}
	_, found := h.operationTurn(id)
	return found
}

func (h *handle) operationTurn(id string) (string, bool) {
	for turn, ops := range h.routes.turns {
		if slices.ContainsFunc(ops, func(op catalog.Operation) bool { return op.ID == id }) {
			return turn, true
		}
	}
	return "", false
}

// For unkeyed terminal notifications require the same owned generation,
// observed native run/settle pair and an independent idle certificate.
func (h *handle) settleRouteTurn(w *execution.Session, turn string, outcome driver.TurnOutcome) {
	if turn == "" && w != nil && w.ExecutionPolicy().UnkeyedTurns {
		h.beginRouteSettlement(w, outcome)
		return
	}
	h.finishRouteOps(turn, outcome)
}

// An unkeyed run requires independent idle proof before settlement.
type routeSettlement struct {
	w            *execution.Session
	epoch        uint64
	operation    string
	outcome      driver.TurnOutcome
	waitForAbort bool
	inFlight     bool
	retryBackoff
}

func (p *routeSettlement) retryChan() <-chan time.Time {
	if p == nil {
		return nil
	}
	return p.retry
}

func (h *handle) beginRouteSettlement(w *execution.Session, outcome driver.TurnOutcome) {
	r := &h.routes
	if r.settle != nil {
		return // a second terminal event cannot change the first outcome
	}
	p := &routeSettlement{w: w, epoch: r.epoch, outcome: outcome}
	if ops := r.turns[""]; len(ops) != 0 {
		p.operation = ops[0].ID
	}
	if (p.operation != "" && outcome != driver.TurnCompleted || r.stopping) && w.ExecutionPolicy().WaitForAbort {
		primary, _, found := h.s.primaryFileInstance()
		p.waitForAbort = found && primary.ID == r.writerInstance
	}
	r.settle = p
	h.probeRouteSettlement()
}

func (h *handle) probeRouteSettlement() {
	p := h.routes.settle
	if p == nil || p.inFlight {
		return
	}
	p.retry = nil
	if p.w != h.routes.writer || p.epoch != h.routes.epoch {
		h.routes.settle = nil
		return
	}
	again := func() {
		p.inFlight = false
		p.backoff(100*time.Millisecond, 5*time.Second)
	}
	if h.routes.awaitingReceipt() {
		again()
		return
	}
	p.inFlight = true
	activity := h.routes.activity
	h.goWithTimeout(h.s.ctx, startTimeout, func(ctx context.Context) {
		idleErr := checkWriterIdle(ctx, p.w)
		h.post(func() {
			if h.routes.settle != p || h.routes.writer != p.w || h.routes.epoch != p.epoch {
				return
			}
			if idleErr != nil || h.routes.activity != activity || h.routes.awaitingReceipt() ||
				p.waitForAbort && h.routes.stopping || p.operation == "" && h.busy() {
				again()
				return
			}
			h.routes.settle = nil
			if p.operation == "" {
				h.drainTailHistory()
			} else if ops := h.routes.turns[""]; len(ops) > 0 && ops[0].ID == p.operation {
				h.finishRouteOps("", p.outcome)
			}
		})
	})
}
