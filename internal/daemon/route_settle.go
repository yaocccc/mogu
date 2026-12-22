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
	AdvanceOperation(context.Context, string, string, string, string, string) (catalog.Operation, error)
	RegisterOperation(context.Context, catalog.Operation, []byte) (catalog.Operation, bool, error)
	CheckTail(context.Context, string) error
}

type terminalKind uint8

const (
	persistTerminal terminalKind = iota
	readPermit                   // failed send_attempting CAS with uncertain outcome
	readRequeue                  // failed queued CAS; still owns a queue reservation
)

// Terminal evidence is independent of the native writer. Only retry the CAS,
// never the input, and keep each failed operation even if its turn is gone.
type terminalWrite struct {
	kind                   terminalKind
	op                     catalog.Operation // persistTerminal only; readbacks use routes.sending
	state, receipt, reason string
}

func (h *handle) writeTerminal(j *routeInput, state, receipt, reason string) error {
	err := h.advance(j, state, receipt, reason)
	if err == nil {
		return nil
	}
	row, e := h.s.index.Operation(h.s.ctx, j.op.ID)
	if e == nil && (terminalOperation(row.State) || row.State == state && row.Reason == reason) {
		j.op = row
		h.notifyOperation(row)
		return nil
	}
	h.deferReceipt(j.op.ID, terminalWrite{kind: persistTerminal, op: j.op, state: state, receipt: receipt, reason: reason})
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
	return ok && w.kind != persistTerminal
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
		case readPermit, readRequeue:
			h.routes.removeTerminal(id)
			if j := h.routes.sending; j != nil && j.op.ID == id {
				h.readFailedTransition(j, d.kind, d.reason)
			}
		case persistTerminal:
			if h.writeTerminal(&routeInput{op: d.op}, d.state, d.receipt, d.reason) == nil {
				h.routes.removeTerminal(id)
			}
		}
	}
	h.publish()
	h.pumpRoute()
}

func terminalOperation(state string) bool {
	return state == "completed" || state == "failed" || state == "cancelled" || state == "acknowledged"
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
	j := routeInput{op: d.op}
	if j.op.State != "accepted" {
		reason := ""
		if d.mode == lostReceipt && d.lateTurnReceipt {
			reason = "terminal_unknown"
		}
		if err := h.advance(&j, "accepted", d.receipt.TurnID, reason); err != nil {
			row, e := h.s.index.Operation(h.s.ctx, j.op.ID)
			if e == nil && terminalOperation(row.State) {
				h.notifyOperation(row)
				h.routes.acceptedDebt = nil
				h.reconcileIdleTail()
				h.publish()
				return
			}
			if e != nil || row.State != "accepted" || row.Receipt != d.receipt.TurnID {
				d.backoff(time.Second, 10*time.Second)
				return
			}
			j.op = row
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
	h.replayDisplay()
	ok, seen := r.earlyEnd[turn]
	if seen {
		delete(r.earlyEnd, turn)
		h.settleRouteTurn(r.writer, turn, ok)
	}
	return seen
}

// Terminal evidence can precede idle and receipt persistence.
func (r *routeState) endedOperation(id string) bool {
	for p := r.settle; p != nil; p = p.next {
		if p.ids[id] {
			return true
		}
	}
	return false
}

func (h *handle) currentRouteOperation(id string) bool {
	if h.routes.endedOperation(id) {
		return false
	}
	if j := h.routes.sending; j != nil && j.dispatch != dispatchRedirected && j.op.ID == id {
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
func (h *handle) settleRouteTurn(w *execution.Session, turn string, ok bool) {
	if turn != "" || w == nil || !w.ExecutionPolicy().UnkeyedTurns {
		if ops := h.routes.turns[turn]; len(ops) > 0 {
			h.finishRouteOps(turn, ok, ops, nil)
		}
		return
	}
	h.beginRouteSettlement(w, turn, ok)
}

type settlementProbe uint8

const (
	probePending settlementProbe = iota // waiting for the preceding node
	probeBackoff
	probeInFlight
	probeHeld // stopped queue vetoed idle; wait for a clear
)

// A settled notification describes only the operations admitted at that edge.
// Rechecking idle must not consume a newer operation on an unkeyed writer.
type routeSettlement struct {
	next         *routeSettlement // ordered by terminal notification, owned by the actor
	w            *execution.Session
	epoch        uint64
	turn         string
	ids          map[string]bool
	overlap      string // an unacknowledged input spanning two observed runs
	ok           bool
	probe        settlementProbe
	primaryQueue bool // primary stop semantics; secondary idle proof is independent of abort ACK
	stopQueue    *driver.QueueSnapshot
	retained     bool // keep a stopped turn idle on screen through the post-clear probe
	retryBackoff
}

func (p *routeSettlement) retryChan() <-chan time.Time {
	if p == nil || p.probe != probeBackoff {
		return nil
	}
	return p.retry
}

func (h *handle) clearRouteSettlement() {
	h.routes.settle = nil
	h.routes.startedInput = ""
}

// A terminal edge can race a follow-up's write. Only a distinct native
// start AND a Started receipt can move that input to the next run. The
// owning writer's usual idle proof is still required for both outcomes.
func (h *handle) separateStartedInput() {
	r := &h.routes
	id := r.startedInput
	r.startedInput = ""
	pending := false
	if j := r.sending; j != nil && j.dispatch == dispatchAwaitReceipt && j.op.Intent != "next" {
		id, pending = j.op.ID, true
	}
	if id == "" || len(r.turns[""]) == 0 {
		return
	}
	for p := r.settle; p != nil; p = p.next {
		if p.ids[id] {
			if pending {
				p.overlap = id
			} else {
				delete(p.ids, id)
			}
			return
		}
	}
}

func (r *routeState) startedAck(id string) {
	for p := r.settle; p != nil; p = p.next {
		if p.overlap == id {
			delete(p.ids, id)
			p.overlap = ""
			return
		}
	}
	// The RPC response may have overtaken the native events.
	r.startedInput = id
}

func (h *handle) beginRouteSettlement(w *execution.Session, turn string, ok bool) {
	p := &routeSettlement{probe: probePending, w: w, epoch: h.routes.epoch, turn: turn, ids: map[string]bool{}, ok: ok}
	if (!ok || h.routes.stopping) && w.ExecutionPolicy().PrimaryStopQueue {
		primary, _, found := h.s.primaryFileInstance()
		p.primaryQueue = found && primary.ID == h.routes.writerInstance
		if q := h.routes.live.state.Queue; p.primaryQueue && !ok && q != nil && len(q.Steering)+len(q.FollowUp) != 0 {
			p.stopQueue = q
		}
	}
	for _, op := range h.routes.turns[turn] {
		p.ids[op.ID] = true
	}
	if j := h.routes.sending; j != nil && j.dispatch == dispatchAwaitReceipt {
		p.ids[j.op.ID] = true
	}
	// An unkeyed terminal edge also covers inputs already ACKed by this
	// writer but not yet recorded. The probe waits for the ledger retry.
	if h.routes.acceptedFor(w, turn) {
		p.ids[h.routes.acceptedDebt.op.ID] = true
	}
	// Discard IDs covered by earlier terminal events, including any
	// waiting behind the current idle probe. Keep their original outcome.
	for prior := h.routes.settle; prior != nil; prior = prior.next {
		for id := range prior.ids {
			// A late ACK decides which of these two edges owns the
			// overlapping input. Queued stays with the first edge.
			if id != prior.overlap {
				delete(p.ids, id)
			}
		}
		if len(p.ids) == 0 {
			return
		}
		if prior.next == nil {
			prior.next = p
			return
		}
	}
	h.routes.settle = p
	h.probeRouteSettlement()
}

func (h *handle) finishSettlement(p *routeSettlement) {
	var done, other []catalog.Operation
	for _, op := range h.routes.turns[p.turn] {
		if p.ids[op.ID] {
			done = append(done, op)
		} else {
			other = append(other, op)
		}
	}
	if len(done) == 0 {
		if len(p.ids) == 0 {
			h.pumpRoute()
		}
		return
	}
	h.finishRouteOps(p.turn, p.ok, done, other)
}

func (h *handle) probeRouteSettlement() {
	p := h.routes.settle
	if p == nil || p.probe == probeInFlight {
		return
	}
	p.retry = nil
	if p.w != h.routes.writer || p.epoch != h.routes.epoch {
		h.clearRouteSettlement()
		return
	}
	again := func() {
		p.probe = probeBackoff
		p.backoff(100*time.Millisecond, 5*time.Second)
	}
	if h.routes.awaitingReceipt() {
		again()
		return
	}
	if q := p.stopQueue; q != nil {
		// The pending count can omit steering. A snapshot conflicting
		// with idle can veto it, never prove consumption or withdrawal.
		r := &h.routes
		matched, _ := matchNativeQueue(r.turns[p.turn], r.nativeQueued, *q)
		if slices.ContainsFunc(matched, func(op catalog.Operation) bool { return p.ids[op.ID] }) {
			p.probe = probeHeld
			p.retained, r.paused = true, true
			h.publish()
			return
		}
		p.stopQueue = nil
	}
	p.probe = probeInFlight
	activity := h.routes.activity
	h.goWithTimeout(h.s.ctx, startTimeout, func(ctx context.Context) {
		idleErr := checkWriterIdle(ctx, p.w)
		h.post(func() {
			if h.routes.settle != p || p.probe != probeInFlight || h.routes.writer != p.w || h.routes.epoch != p.epoch {
				return
			}
			if idleErr != nil || h.routes.activity != activity || h.routes.awaitingReceipt() ||
				p.primaryQueue && h.routes.stopping || len(p.ids) == 0 && h.busy() {
				again()
				return
			}
			h.routes.settle = p.next
			if p.next != nil {
				defer h.probeRouteSettlement()
			}
			h.finishSettlement(p)
		})
	})
}
