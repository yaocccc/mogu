package daemon

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

func samePiTail(a, b os.FileInfo) bool {
	return a != nil && b != nil && b.Mode().IsRegular() && pi.SingleLink(b) && session.SameFileVersion(a, b)
}

type piBranchProof interface {
	driver.IdleProof
	BranchEvidence() (driver.TurnOutcome, int64, int64, error)
	Selected() os.FileInfo
	CWD() string
}

// Caller owns reserveLogicalOpen. Check native evidence without starting a writer.
func (s *Server) reconcileOpen(ctx context.Context, id, file string, selected os.FileInfo) {
	if file != "" {
		s.mu.Lock()
		owned := s.files[file] != nil
		s.mu.Unlock()
		if owned {
			return
		}
	}
	ev := s.inspectIdleTurns(ctx, id, selected)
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
func (s *Server) inspectIdleTurns(ctx context.Context, id string, selected os.FileInfo) *idleTurnEvidence {
	m, err := s.index.CurrentMember(ctx, id)
	if err != nil || (m.Key.Kind != "pi" && m.Key.Kind != "codex") || m.Availability != "available" {
		return nil
	}
	ops, err := s.index.TurnCandidates(ctx, id)
	if err != nil || len(ops) == 0 {
		return nil
	}
	instance, availability := s.describe([]catalog.Member{m})
	if m.Key.Kind == "pi" {
		instance = m.Instance
	}
	i, ok := s.backends.Lookup(instance)
	if !ok || availability != "available" || s.blockedRouteWriter(instance, m.Key) {
		return nil
	}
	reader, ok := i.Driver.(driver.TurnEvidenceReader)
	prover, canProve := i.Driver.(driver.IdleProver)
	if (!ok && m.Key.Kind == "codex") || !canProve {
		return nil
	}
	proof, err := prover.AcquireIdle(ctx, m.Key)
	if err != nil || proof == nil {
		return nil
	}
	ev := &idleTurnEvidence{proof: proof, key: m.Key, ops: ops, outcomes: make(map[string]driver.TurnOutcome)}
	if m.Key.Kind == "pi" {
		p, ok := proof.(piBranchProof)
		row, err := s.index.Get(ctx, id)
		if !ok || err != nil || (p.CWD() != row.RawCWD && (!filepath.IsAbs(p.CWD()) || filepath.Clean(p.CWD()) != row.CWD)) || selected != nil && !samePiTail(p.Selected(), selected) {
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
	for _, op := range ops {
		if op.State != "accepted" || op.Receipt == "" {
			continue
		}
		if _, read := ev.outcomes[op.Receipt]; read { // steer and next may share a native turn
			continue
		}
		out, err := reader.ReadTurnEvidence(ctx, m.Key, op.Receipt)
		if err != nil {
			proof.Close()
			return nil
		}
		ev.outcomes[op.Receipt] = out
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
		out := ev.outcomes[op.Receipt]
		if ev.key.Kind == "pi" {
			out = ev.outcomes[op.ID]
		}
		if op.State == "accepted" && out == driver.NoTurnEvidence {
			continue
		}
		if ev.proof.Check() != nil {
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
	return h.client == nil && h.creation == nil && len(h.routes.turns) == 0 && h.routes.writer == nil && h.routes.sending == nil && h.routes.acceptedDebt == nil && !h.routes.cleanupFenced && !h.routes.transition.Load() && !h.retired && h.logicalID != ""
}

func (h *handle) reconcilePiTail() {
	if h.reconciling || !h.tailIdle() {
		return
	}
	ctx := h.s.ctx
	id, epoch, pending, selected := h.logicalID, h.routes.epoch, len(h.routes.pending), h.selected
	if h.usesController() {
		selected = nil
	}
	h.reconciling = true
	h.ops.Go(func() {
		ev := h.s.inspectIdleTurns(ctx, id, selected)
		if !h.post(func() {
			h.reconciling = false
			if h.logicalID != id || h.routes.epoch != epoch || !h.tailIdle() || selected != nil && !samePiTail(selected, h.selected) {
				if ev != nil {
					ev.proof.Close()
				}
				// A newer writer may already have exited while this probe was
				// running. Its exit trigger coalesced; never reuse the old proof.
				if h.logicalID == id && h.routes.epoch != epoch && h.tailIdle() {
					h.reconcilePiTail()
				}
				return
			}
			// An acknowledge may have removed a pending op while this probe
			// was in flight; its own trigger then coalesced with this one.
			recheck := len(h.routes.pending) < pending
			changed := h.s.commitIdleTurns(ctx, ev)
			if len(changed) > 0 {
				h.routes.deliveryChecked = false
				for _, o := range changed {
					h.notifyOperation(o)
				}
				if len(h.routes.queue) == 0 && h.s.index.CheckTail(ctx, id) == nil {
					h.routes.paused = false
				}
				h.publish()
			}
			if recheck {
				h.reconcilePiTail()
			}
		}) && ev != nil {
			ev.proof.Close()
		}
	})
}
