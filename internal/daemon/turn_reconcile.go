package daemon

import (
	"context"
	"os"
	"slices"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

func sameSelectedFile(a, b os.FileInfo) bool {
	return a != nil && b != nil && b.Mode().IsRegular() && session.SingleLink(b) && session.SameFileVersion(a, b)
}

type branchProof interface {
	driver.IdleProof
	BranchEvidence() (driver.TurnOutcome, int64, int64, error)
	Selected() os.FileInfo
	CWD() string
}

// Caller owns reserveLogicalOpen. Check native evidence without starting a writer.
func (s *Server) reconcileOpen(ctx context.Context, id, file string, selected os.FileInfo) {
	if file != "" && s.hasFileHandle(file) {
		return
	}
	ev := s.inspectIdleTurns(ctx, id, selected, nil)
	s.commitIdleTurns(ctx, ev)
}

type idleTurnEvidence struct {
	proof    driver.IdleProof
	key      driver.NativeKey
	ops      []catalog.Operation
	outcomes map[string]driver.TurnOutcome
}

// Read outside the actor. Do not expose partial observations on any failed
// native read. The caller takes ownership of the proof on success.
func (s *Server) inspectIdleTurns(ctx context.Context, id string, selected os.FileInfo, receipt *catalog.Operation) *idleTurnEvidence {
	sess, err := s.index.GetSession(ctx, id)
	if err != nil || !sess.Native.Present() {
		return nil
	}
	m := sess.Native
	policy := backend.IndexPolicy(m.Key.Kind).IdleEvidence
	if m.Availability != "available" || (policy != driver.BranchEvidence && policy != driver.ReceiptEvidence) {
		return nil
	}
	ops, err := s.index.TurnCandidates(ctx, id)
	if err != nil || len(ops) == 0 {
		return nil
	}
	if receipt != nil {
		// Check that the startup receipt still needs reconciliation. A branch
		// tip may belong to a later turn and cannot identify this receipt.
		if policy != driver.ReceiptEvidence || sess.Hidden || !slices.Contains(ops, *receipt) {
			return nil
		}
		ops = []catalog.Operation{*receipt}
	}
	instance, availability := s.describe(m)
	if policy == driver.BranchEvidence {
		instance = m.Instance
	}
	i, ok := s.backends.Lookup(instance)
	if !ok || !driverMatchesKey(i, m.Key) || availability != "available" || s.blockedRouteWriter(instance, m.Key) {
		return nil
	}
	reader, ok := i.Driver.(driver.TurnEvidenceReader)
	prover, canProve := i.Driver.(driver.IdleProver)
	if (!ok && policy == driver.ReceiptEvidence) || !canProve {
		return nil
	}
	proof, err := prover.AcquireIdle(ctx, m.Key)
	if err != nil || proof == nil {
		return nil
	}
	ev := &idleTurnEvidence{proof: proof, key: m.Key, ops: ops, outcomes: make(map[string]driver.TurnOutcome)}
	if policy == driver.BranchEvidence {
		p, ok := proof.(branchProof)
		if !ok || !sess.MatchesCWD(p.CWD()) || selected != nil && !sameSelectedFile(p.Selected(), selected) {
			proof.Close()
			return nil
		}
		out, stamp, user, err := p.BranchEvidence()
		if err != nil {
			proof.Close()
			return nil
		}
		for _, op := range ops {
			if op.State == "accepted" {
				ev.outcomes[op.ID] = driver.TurnInterrupted
				if op.EvidenceAfter > 0 && user >= op.EvidenceAfter && stamp >= user && stamp <= time.Now().UnixMilli() {
					ev.outcomes[op.ID] = out
				}
			}
		}
		return ev
	}
	turns := make(map[string]driver.TurnOutcome)
	for _, op := range ops {
		if op.State != "accepted" || op.Receipt == "" {
			continue
		}
		if out, read := turns[op.Receipt]; read { // steer and next may share a native turn
			ev.outcomes[op.ID] = out
			continue
		}
		out, err := reader.ReadTurnEvidence(ctx, m.Key, op.Receipt)
		if err != nil {
			proof.Close()
			return nil
		}
		turns[op.Receipt] = out
		ev.outcomes[op.ID] = out
	}
	// Acknowledged submits (including lost ACK without a turn ID) need
	// authenticated, complete native history, not a fabricated turn lookup.
	if len(ev.outcomes) == 0 {
		if _, err := i.Driver.ReadHistory(ctx, m.Key, driver.Span{}); err != nil {
			proof.Close()
			return nil
		}
	}
	return ev
}

func (s *Server) commitIdleTurns(ctx context.Context, ev *idleTurnEvidence) []catalog.Operation {
	if ev == nil {
		return nil
	}
	defer ev.proof.Close()
	var changed []catalog.Operation
	for _, op := range ev.ops {
		out := ev.outcomes[op.ID]
		if op.State == "accepted" && out == driver.NoTurnEvidence {
			continue
		}
		if ev.proof.Check() != nil {
			break
		}
		n, err := s.index.ResolveTurn(ctx, ev.key, op, out)
		if err == nil {
			s.refreshInbox(n.LogicalID, n.ID, "")
			changed = append(changed, n)
		}
	}
	return changed
}

func (h *handle) tailIdle() bool {
	return h.creation == nil && len(h.routes.turns) == 0 && h.routes.writer == nil && h.routes.sending == nil && h.routes.acceptedDebt == nil && !h.routes.cleanupFenced && !h.routes.mutating() && !h.retired && h.logicalID != ""
}

func (h *handle) reconcileIdleTail() {
	if h.reconciling || !h.tailIdle() {
		return
	}
	ctx := h.s.ctx
	id, epoch, pending := h.logicalID, h.routes.epoch, len(h.routes.pending)
	h.reconciling = true
	h.ops.Go(func() {
		ev := h.s.inspectIdleTurns(ctx, id, nil, nil)
		if !h.post(func() {
			h.reconciling = false
			if h.logicalID != id || h.routes.epoch != epoch || !h.tailIdle() {
				if ev != nil {
					ev.proof.Close()
				}
				// A newer writer may already have exited while this probe was
				// running. Its exit trigger coalesced; never reuse the old proof.
				if h.logicalID == id && h.routes.epoch != epoch && h.tailIdle() {
					h.reconcileIdleTail()
				}
				return
			}
			// An acknowledge may have removed a pending op while this probe
			// was in flight; its own trigger then coalesced with this one.
			recheck := len(h.routes.pending) < pending
			changed := h.s.commitIdleTurns(ctx, ev)
			if len(changed) > 0 {
				h.routes.presentation.refresh()
				for _, o := range changed {
					h.notifyOperation(o)
				}
				h.publish()
			}
			if recheck {
				h.reconcileIdleTail()
			}
		}) && ev != nil {
			ev.proof.Close()
		}
	})
}
