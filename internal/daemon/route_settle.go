package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
)

// Terminal evidence is independent of the native writer. Only retry the CAS,
// never the input, and keep each failed operation even if its turn is gone.
type terminalWrite struct {
	op                     catalog.Operation
	state, receipt, reason string
}

func (h *handle) writeTerminal(j *routeInput, state, receipt, reason string) error {
	err := h.advance(j, state, receipt, reason)
	if err == nil {
		return nil
	}
	if row, e := h.s.index.Operation(h.s.ctx, j.op.ID); e == nil {
		if terminalOperation(row.State) || row.State == state && row.Reason == reason {
			j.op = row
			h.notifyOperation(row)
			return nil
		}
	}
	if h.routes.terminalDebt == nil {
		h.routes.terminalDebt = make(map[string]terminalWrite)
	}
	h.routes.terminalDebt[j.op.ID] = terminalWrite{j.op, state, receipt, reason}
	if h.routes.terminalRetry == nil {
		h.routes.terminalRetry = time.After(time.Second)
	}
	return err
}
func (h *handle) retryTerminal() {
	h.routes.terminalRetry = nil
	for id, d := range h.routes.terminalDebt {
		if h.writeTerminal(&routeInput{op: d.op}, d.state, d.receipt, d.reason) == nil {
			delete(h.routes.terminalDebt, id)
		}
	}
	h.publish()
	h.pumpRoute()
}

func terminalOperation(state string) bool {
	switch state {
	case "completed", "failed", "cancelled", "acknowledged":
		return true
	}
	return false
}

type checkpointBarrier struct {
	w                 *execution.Session
	epoch             uint64
	probing           bool
	unverifiedHandoff bool
}

func (h *handle) verifyCheckpoint(p *peer, f proto.Frame) {
	b := h.routes.checkpoint
	fail := func() { p.reply(f.ID, nil, logicalUnavailable("history_checkpoint_unverified")) }
	if b.probing || h.routes.sending != nil || len(h.routes.turns) > 0 || h.routes.settle != nil || h.busy() || h.routes.writer != b.w || h.routes.epoch != b.epoch || h.routes.closing != nil {
		fail()
		return
	}
	b.probing = true
	id, activity := h.logicalID, h.routes.activity
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(p.ctx, startTimeout)
		defer cancel()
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
	lost    bool
	delay   time.Duration
}

func (h *handle) retryAccepted() {
	h.routes.acceptedRetry = nil
	d := h.routes.acceptedDebt
	if d == nil {
		return
	}
	again := func() {
		d.delay = min(max(time.Second, d.delay*2), 10*time.Second)
		h.routes.acceptedRetry = time.After(d.delay)
	}
	j := routeInput{op: d.op}
	if j.op.State != "accepted" {
		if err := h.advance(&j, "accepted", d.receipt.TurnID, ""); err != nil {
			row, e := h.s.index.Operation(h.s.ctx, j.op.ID)
			if e == nil && terminalOperation(row.State) {
				h.notifyOperation(row)
				h.routes.acceptedDebt = nil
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
	if d.writer != nil && pi.PromptHandled(d.receipt) {
		_ = h.writeTerminal(&j, "completed", "", "")
	} else if d.lost || d.epoch != h.routes.epoch || h.routes.writer != d.writer || d.writer != nil && d.writer.Source().Key != d.key {
		_ = h.writeTerminal(&j, "accepted", "", "terminal_unknown")
	} else {
		turn := d.receipt.TurnID
		if h.routes.turns == nil {
			h.routes.turns = map[string][]catalog.Operation{}
		}
		h.routes.turns[turn] = append(h.routes.turns[turn], j.op)
		h.beginRouteWork(turn)
		h.replayDisplay()
		if ok, seen := h.routes.earlyEnd[turn]; seen {
			delete(h.routes.earlyEnd, turn)
			h.settleRouteTurn(d.writer, turn, ok)
		}
	}
	h.routes.acceptedDebt = nil
	h.reconcilePiTail()
	h.publish()
}
func (h *handle) currentRouteOperation(id string) bool {
	if j := h.routes.sending; j != nil && !j.redirected && j.op.ID == id {
		return true
	}
	for _, ops := range h.routes.turns {
		for _, op := range ops {
			if op.ID == id {
				return true
			}
		}
	}
	return false
}

// A settled notification describes only the operations admitted at that edge.
// Rechecking idle must not consume a newer operation on an unkeyed Pi writer.
type routeSettlement struct {
	w                               *execution.Session
	epoch                           uint64
	turn                            string
	ids                             map[string]bool
	ok, unkeyed, segmented, probing bool
	delay                           time.Duration
}

func (h *handle) clearRouteSettlement() {
	h.routes.settle = nil
	h.routes.settleNext = nil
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
	if d := h.routes.acceptedDebt; unkeyed && d != nil && d.writer == w && d.epoch == p.epoch && d.receipt.TurnID == turn && !d.lost && !pi.PromptHandled(d.receipt) {
		p.ids[d.op.ID] = true
	}
	if prior := h.routes.settle; prior != nil {
		// A new cycle can settle before the previous idle probe returns.
		// Never reinterpret an already correlated terminal result.
		for id := range prior.ids {
			delete(p.ids, id)
		}
		for _, prior := range h.routes.settleNext {
			for id := range prior.ids {
				delete(p.ids, id)
			}
		}
		if len(p.ids) > 0 {
			h.routes.settleNext = append(h.routes.settleNext, p)
		}
		return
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
	if h.routes.sending != nil || h.routes.acceptedDebt != nil {
		again()
		return
	}
	p.probing = true
	id, activity := h.logicalID, h.routes.activity
	h.ops.Go(func() {
		ctx, cancel := context.WithTimeout(h.s.ctx, startTimeout)
		defer cancel()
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
			if idleErr != nil || h.routes.activity != activity || h.routes.sending != nil || h.routes.acceptedDebt != nil || len(p.ids) == 0 && h.busy() {
				again()
				return
			}
			h.routes.settle = nil
			if len(h.routes.settleNext) > 0 {
				h.routes.settle = h.routes.settleNext[0]
				h.routes.settleNext = h.routes.settleNext[1:]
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
					if h.busy() {
						return
					}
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
