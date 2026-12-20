package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
)

// Until the reply, neither an idle probe nor a second command may decide
// the fate of these inputs. A forced writer release invalidates the token.
type nativeWithdrawal struct {
	queued map[string][sha256.Size]byte
}

func (h *handle) beginWithdrawal() *nativeWithdrawal {
	d := &nativeWithdrawal{queued: maps.Clone(h.routes.piQueued)}
	h.routes.withdrawal = d
	h.publish()
	return d
}

func (h *handle) routeDequeue(p *peer, id uint64) error {
	r := &h.routes
	if !h.ownerCapabilities().Dequeue || h.hidden {
		return logicalUnavailable("read_only")
	}
	if r.awaitingReceipt() || r.stopping || r.compact != nil || r.openingCommands {
		return driver.ErrBusy
	}
	m, err := h.nativeOwner(p, false)
	if err != nil {
		return err
	}
	w, epoch := r.writer, r.epoch
	if w == nil {
		p.reply(id, proto.DequeueResult{}, nil)
		return nil
	}
	if w.Source().Key != m.Key || w.Source().Epoch != epoch {
		return logicalUnavailable("binding_changed")
	}
	d := h.beginWithdrawal()
	h.goWithTimeout(h.s.ctx, startTimeout, func(ctx context.Context) {
		q, err := w.Dequeue(ctx)
		if !h.post(func() {
			if w != r.writer || epoch != r.epoch || r.bindingClosing() {
				err = driver.ErrDeliveryUnknown
			}
			h.finishWithdrawal(p, id, d, q, err)
		}) {
			p.reply(id, nil, withdrawalUnknown())
		}
	})
	return nil
}

func (h *handle) directDequeue(p *peer, id uint64) {
	r := &h.routes
	if r.awaitingReceipt() || r.stopping || h.inflight >= 32 {
		p.reply(id, nil, routeError(driver.ErrBusy))
		return
	}
	if h.client == nil || h.phase != proto.PhaseLive || r.bindingClosing() || h.hidden {
		p.reply(id, nil, logicalUnavailable("binding_changed"))
		return
	}
	d := h.beginWithdrawal()
	h.call(pirpc.Dequeue(), startTimeout, func(raw json.RawMessage, err error) {
		var q driver.QueueSnapshot
		if err == nil {
			q, err = pirpc.DequeueReceipt(raw)
		} else if _, rejected := errors.AsType[*rpc.ResponseError](err); rejected {
			err = driver.ErrUnavailable
		} else {
			err = driver.ErrDeliveryUnknown
		}
		h.finishWithdrawal(p, id, d, q, err)
		h.checkPiSettlement()
	}, func() { p.reply(id, nil, withdrawalUnknown()) })
}

func withdrawalUnknown() error {
	return problem(proto.CodeUnknown, "native withdrawal outcome unknown; not retried")
}

func (h *handle) finishWithdrawal(p *peer, id uint64, d *nativeWithdrawal, q driver.QueueSnapshot, err error) {
	r := &h.routes
	if r.withdrawal != d {
		p.reply(id, nil, withdrawalUnknown())
		return
	}
	r.withdrawal = nil
	out := proto.DequeueResult{Steering: q.Steering, FollowUp: q.FollowUp}
	ops := r.turns[""]
	switch {
	case errors.Is(err, driver.ErrDeliveryUnknown):
		// An empty queue after a lost reply proves neither consumption nor
		// withdrawal. Keep these admissions unresolved, not the running turn.
		var uncertain, other []catalog.Operation
		for _, op := range ops {
			if _, ok := d.queued[op.ID]; ok {
				uncertain = append(uncertain, op)
			} else {
				other = append(other, op)
			}
		}
		if len(uncertain) > 0 {
			h.settleRouteOps("", "terminal_unknown", uncertain, other)
		}
		err = withdrawalUnknown()
	case err == nil:
		// Both lists are exhaustive. Anything captured before this clear
		// and not returned has left the native queues, even if its turn
		// is still running. A later clear cannot speak for those inputs.
		for id := range d.queued {
			delete(r.piQueued, id)
		}
		if taken, remaining := dequeuedOps(ops, d.queued, out); len(taken) > 0 {
			h.settleRouteOps("", "dequeued", taken, remaining)
		}
	}
	h.publish()
	h.pumpRoute()
	if err == nil && !h.usesController() {
		h.requestRefresh(func() { p.reply(id, out, nil) })
		return
	}
	p.reply(id, out, routeError(err))
}

// Each native queue is FIFO. Match from the tail so an identical message
// already consumed at the head is not marked as withdrawn.
func dequeuedOps(ops []catalog.Operation, queued map[string][sha256.Size]byte, result proto.DequeueResult) (taken, remaining []catalog.Operation) {
	if len(queued) == 0 || len(result.Steering)+len(result.FollowUp) == 0 {
		return nil, ops
	}
	counts := func(texts []string) map[[sha256.Size]byte]int {
		n := make(map[[sha256.Size]byte]int)
		for _, text := range texts {
			n[sha256.Sum256([]byte(text))]++
		}
		return n
	}
	queues := map[string]map[[sha256.Size]byte]int{
		"steer":    counts(result.Steering),
		"followUp": counts(result.FollowUp),
	}
	for _, op := range slices.Backward(ops) {
		digest, ok := queued[op.ID]
		q := queues[op.Intent]
		if ok && q[digest] > 0 {
			taken = append(taken, op)
			q[digest]--
		} else {
			remaining = append(remaining, op)
		}
	}
	slices.Reverse(remaining)
	return taken, remaining
}
