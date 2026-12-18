package daemon

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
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
	Checkpoint(context.Context, catalog.Segment, catalog.Boundary, uint64) error
	CheckTail(context.Context, string) error
}

// Terminal evidence is independent of the native writer. Only retry the CAS,
// never the input, and keep each failed operation even if its turn is gone.
type terminalWrite struct {
	op                     catalog.Operation
	state, receipt, reason string
	readback               string // failed pre-send transition, still owned by routes.sending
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
	h.deferReceipt(terminalWrite{op: j.op, state: state, receipt: receipt, reason: reason})
	return err
}

func (h *handle) deferReceipt(d terminalWrite) {
	maputil.Put(&h.routes.terminalDebt, d.op.ID, d)
	if h.routes.terminalRetry == nil {
		h.routes.terminalRetry = time.After(time.Second)
	}
}
func (h *handle) retryTerminal() {
	h.routes.terminalRetry = nil
	for id, d := range h.routes.terminalDebt {
		if d.readback != "" {
			delete(h.routes.terminalDebt, id)
			if j := h.routes.sending; j != nil && j.op.ID == id {
				h.readFailedTransition(j, d.readback, d.reason)
			}
			continue
		}
		if h.writeTerminal(&routeInput{op: d.op}, d.state, d.receipt, d.reason) == nil {
			delete(h.routes.terminalDebt, id)
		}
	}
	h.publish()
	h.pumpRoute()
}

func terminalOperation(state string) bool {
	return state == "completed" || state == "failed" || state == "cancelled" || state == "acknowledged"
}

type checkpointBarrier struct {
	w                 *execution.Session
	epoch             uint64
	probing           bool
	unverifiedHandoff bool
}

func (h *handle) verifyCheckpoint(p *peer, f sessionCall) {
	b := h.routes.checkpoint
	fail := func() { p.reply(f.ID, nil, logicalUnavailable("history_checkpoint_unverified")) }
	if b.probing || h.routes.inFlight() || h.routes.settle != nil || h.busy() || h.routes.writer != b.w || h.routes.epoch != b.epoch || h.routes.closing != nil {
		fail()
		return
	}
	b.probing = true
	id, activity := h.logicalID, h.routes.activity
	h.goWithTimeout(p.ctx, startTimeout, func(ctx context.Context) {
		g, bound, end, e := h.s.currentProgress(ctx, id, b.w)
		h.post(func() {
			b.probing = false
			if h.routes.checkpoint != b || h.logicalID != id || h.routes.writer != b.w || h.routes.epoch != b.epoch || h.routes.activity != activity || h.routes.closing != nil || e != nil || h.s.ledger.Checkpoint(p.ctx, g, bound, end) != nil {
				fail()
				return
			}
			h.routes.checkpoint = nil
			if h.failure == "history_checkpoint_unverified" {
				h.failure = ""
			}
			h.publish()
			h.routeRequestReady(p, f)
		})
	})
}

// Retain metadata only. A failed SQL write is not a negative native ACK.
type acceptedDebt struct {
	op      catalog.Operation
	key     driver.NativeKey
	writer  *execution.Session
	epoch   uint64
	receipt driver.Receipt
	waiting bool // interrupted SendAdmitted; no receipt to retry yet
	lost    bool
	delay   time.Duration
}

// Evidence arriving between the native ACK and the receipt commit belongs
// only to the writer and turn that supplied that ACK.
func (r *routeState) acceptedFor(w *execution.Session, turn string) bool {
	d := r.acceptedDebt
	if d == nil || d.waiting || d.lost || w == nil || d.writer != w || r.writer != w || d.epoch != r.epoch {
		return false
	}
	src := w.Source()
	return d.epoch == src.Epoch && d.key == src.Key && d.receipt.State == driver.Accepted &&
		d.receipt.TurnID == turn && !pi.PromptHandled(d.receipt)
}

func (h *handle) retryAccepted() {
	h.routes.acceptedRetry = nil
	d := h.routes.acceptedDebt
	if d == nil || d.waiting {
		return
	}
	again := func() {
		d.delay = min(max(time.Second, d.delay*2), 10*time.Second)
		h.routes.acceptedRetry = time.After(d.delay)
	}
	j := routeInput{op: d.op}
	if j.op.State != "accepted" {
		reason := ""
		if d.lost && d.key.Kind == "codex" {
			reason = "terminal_unknown"
		}
		if err := h.advance(&j, "accepted", d.receipt.TurnID, reason); err != nil {
			row, e := h.s.index.Operation(h.s.ctx, j.op.ID)
			if e == nil && terminalOperation(row.State) {
				h.notifyOperation(row)
				h.routes.acceptedDebt = nil
				h.reconcilePiTail()
				h.publish()
				return
			}
			if e != nil || row.State != "accepted" || row.Receipt != d.receipt.TurnID {
				again()
				return
			}
			j.op = row
		}
		d.op = j.op
	}
	// A saved early end can now check idle immediately.
	h.routes.acceptedDebt = nil
	if d.writer != nil && pi.PromptHandled(d.receipt) {
		_ = h.writeTerminal(&j, "completed", "", "")
	} else if d.lost || d.epoch != h.routes.epoch || h.routes.writer != d.writer || d.writer != nil && d.writer.Source().Key != d.key {
		if j.op.Reason != "terminal_unknown" {
			_ = h.writeTerminal(&j, "accepted", "", "terminal_unknown")
		}
	} else {
		h.trackAccepted(j.op, d.receipt.TurnID)
	}
	h.reconcilePiTail()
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

func (h *handle) currentRouteOperation(id string) bool {
	if j := h.routes.sending; j != nil && !j.redirected && j.op.ID == id {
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

// Pi has unkeyed terminal notifications. Require the same owned generation,
// observed native run/settle pair and an independent idle certificate.
func (h *handle) settleRouteTurn(w *execution.Session, turn string, ok bool) {
	unkeyed := turn == "" && w != nil && w.Source().Key.Kind == "pi"
	segmented := h.segmented()
	if w == nil || !unkeyed && !segmented {
		h.finishTurn(turn, ok)
		return
	}
	h.beginRouteSettlement(w, turn, ok, unkeyed, segmented)
}

// A settled notification describes only the operations admitted at that edge.
// Rechecking idle must not consume a newer operation on an unkeyed Pi writer.
type routeSettlement struct {
	next                            *routeSettlement // ordered by terminal notification, owned by the actor
	w                               *execution.Session
	epoch                           uint64
	turn                            string
	ids                             map[string]bool
	ok, unkeyed, segmented, probing bool
	delay                           time.Duration
}

func (h *handle) clearRouteSettlement() {
	h.routes.settle = nil
	h.routes.settleRetry = nil
}
func (h *handle) beginRouteSettlement(w *execution.Session, turn string, ok, unkeyed, segmented bool) {
	p := &routeSettlement{w: w, epoch: h.routes.epoch, turn: turn, ids: map[string]bool{}, ok: ok, unkeyed: unkeyed, segmented: segmented}
	for _, op := range h.routes.turns[turn] {
		p.ids[op.ID] = true
	}
	if j := h.routes.sending; unkeyed && j != nil && j.op.State == "send_attempting" {
		p.ids[j.op.ID] = true
	}
	// An unkeyed terminal edge also covers inputs already ACKed by this
	// writer but not yet recorded. The probe waits for the ledger retry.
	if unkeyed && h.routes.acceptedFor(w, turn) {
		p.ids[h.routes.acceptedDebt.op.ID] = true
	}
	// Discard IDs covered by earlier terminal events, including any
	// waiting behind the current idle probe. Keep their original outcome.
	for prior := h.routes.settle; prior != nil; prior = prior.next {
		for id := range prior.ids {
			delete(p.ids, id)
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
func (h *handle) probeRouteSettlement() {
	h.routes.settleRetry = nil
	p := h.routes.settle
	if p == nil || p.probing {
		return
	}
	if p.w != h.routes.writer || p.epoch != h.routes.epoch {
		h.clearRouteSettlement()
		return
	}
	again := func() {
		p.delay = min(max(100*time.Millisecond, 2*p.delay), 5*time.Second)
		h.routes.settleRetry = time.After(p.delay)
	}
	if h.routes.awaitingReceipt() {
		again()
		return
	}
	p.probing = true
	id, activity := h.logicalID, h.routes.activity
	h.goWithTimeout(h.s.ctx, startTimeout, func(ctx context.Context) {
		var idleErr, err error
		var g catalog.Segment
		var b catalog.Boundary
		var end uint64
		if p.unkeyed {
			idleErr = checkWriterIdle(ctx, p.w)
		}
		if idleErr == nil && p.segmented {
			g, b, end, err = h.s.currentProgress(ctx, id, p.w)
		}
		h.post(func() {
			if h.routes.settle != p || h.routes.writer != p.w || h.routes.epoch != p.epoch {
				return
			}
			p.probing = false
			if idleErr != nil || h.routes.activity != activity || h.routes.awaitingReceipt() || len(p.ids) == 0 && h.busy() {
				again()
				return
			}
			h.routes.settle = p.next
			if p.next != nil {
				defer h.probeRouteSettlement()
			}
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
			if p.segmented {
				unverified := false
				if err == nil && len(other) == 0 && len(h.routes.turns) == 1 {
					err = h.s.ledger.Checkpoint(h.s.ctx, g, b, end)
					// Keep native read failures and other checkpoint errors distinct
					// from a ledger fence on this specific unverified handoff.
					unverified = p.ids[h.routes.unverifiedTurn] && errors.Is(err, catalog.ErrUnresolved)
				}
				if err != nil {
					h.routes.checkpoint = &checkpointBarrier{w: p.w, epoch: p.epoch, unverifiedHandoff: unverified}
					h.routes.paused = len(h.routes.queue) > 0 || h.routes.paused
					h.failure = "history_checkpoint_unverified"
				}
			}
			h.finishRouteOps(p.turn, p.ok, done, other)
		})
	})
}
