package daemon

import (
	"context"
	"os"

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
	BranchRun(after int64, limit int, verify func(int, string) bool) (driver.TurnOutcome, int64, []int64, error)
	Selected() os.FileInfo
	CWD() string
}

// Caller owns reserveLogicalOpen. Check native evidence without starting a writer.
func (s *Server) reconcileOpen(ctx context.Context, id, file string, selected os.FileInfo) {
	if file != "" && s.hasFileHandle(file) {
		return
	}
	ev := s.inspectIdleTurns(ctx, id, selected)
	if len(s.commitIdleTurns(ctx, ev)) > 0 && ev.subagent {
		// No actor will publish this outcome or the removal of a tail fence.
		s.notifyIndexedSessions()
	}
}

type idleTurnEvidence struct {
	subagent bool
	proof    driver.IdleProof
	instance string
	key      driver.NativeKey
	ops      []catalog.Operation
	outcomes map[string]driver.TurnOutcome
}

// Read outside the actor. Do not expose partial observations on any failed
// native read. The caller takes ownership of the proof on success.
func (s *Server) inspectIdleTurns(ctx context.Context, id string, selected os.FileInfo) *idleTurnEvidence {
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
	ev := &idleTurnEvidence{
		subagent: sess.DelegatedBy != "", proof: proof, instance: instance, key: m.Key,
		ops: ops, outcomes: make(map[string]driver.TurnOutcome),
	}
	if policy == driver.BranchEvidence {
		p, ok := proof.(branchProof)
		if !ok || !sess.MatchesCWD(p.CWD()) || selected != nil && !sameSelectedFile(p.Selected(), selected) {
			proof.Close()
			return nil
		}
		if !s.inspectBranchRun(ctx, p, ev) {
			proof.Close()
			return nil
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
		// A failed open can fence the entire instance during the native read.
		if ev.proof.Check() != nil || s.blockedRouteWriter(ev.instance, ev.key) {
			break
		}
		n, err := s.index.ResolveTurn(ctx, ev.key, op, out)
		if err == nil {
			changed = append(changed, n)
		}
	}
	return changed
}

func (h *handle) tailIdle() bool {
	r := &h.routes
	// A pending stop callback can outlive its writer. Only native ownership
	// and outstanding delivery evidence prevent this read, not the callback.
	return h.creation == nil && !h.retired && h.logicalID != "" &&
		r.writer == nil && r.opening == "" && !r.cleanupFenced && !r.mutating() &&
		len(r.turns) == 0 && !r.awaitingReceipt()
}

func (h *handle) reconcileIdleTail() {
	if h.reconciling || !h.tailIdle() {
		return
	}
	ctx := h.s.ctx
	id, epoch, pending := h.logicalID, h.routes.epoch, len(h.routes.pending)
	h.reconciling = true
	h.ops.Go(func() {
		ev := h.s.inspectIdleTurns(ctx, id, nil)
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
