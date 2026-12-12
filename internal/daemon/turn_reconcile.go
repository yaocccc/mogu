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

// Caller owns reserveLogicalOpen. Resolve against the current open segment,
// not a file alias or the first-discovered member. Neither path starts a writer.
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
	proof         driver.IdleProof
	seg, progress catalog.Segment
	owner         string
	ops           []catalog.Operation
	outcomes      map[string]driver.TurnOutcome
}

// Read outside the actor. Do not expose partial observations on any failed
// native read. The caller takes ownership of the proof on success.
func (s *Server) inspectIdleTurns(ctx context.Context, id string, selected os.FileInfo) *idleTurnEvidence {
	m, err := s.index.CurrentMember(ctx, id)
	if err != nil || (m.Key.Kind != "pi" && m.Key.Kind != "codex") || m.Availability != "available" {
		return nil
	}
	members, err := s.index.Members(ctx, id)
	if err != nil {
		return nil
	}
	seg := catalog.Segment{Key: m.Key}
	var ops []catalog.Operation
	if len(members) == 1 {
		ops, err = s.index.TurnCandidates(ctx, id)
	} else {
		seg, err = s.index.OpenSegment(ctx, id)
		if err != nil || seg.Key != m.Key {
			return nil
		}
		ops, err = s.index.SegmentTurnCandidates(ctx, seg)
	}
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
	ev := &idleTurnEvidence{proof: proof, owner: m.Instance, seg: seg, progress: seg, ops: ops, outcomes: make(map[string]driver.TurnOutcome)}
	if seg.Ordinal > 0 {
		// The confirmed checkpoint must still be on the readable active branch.
		spans := []driver.Span{{After: seg.After}}
		if seg.Tail.Cursor != "" {
			spans = append(spans, driver.Span{After: seg.After, Through: seg.Tail.Cursor, Fingerprint: seg.Tail.Fingerprint}, driver.Span{After: seg.Tail.Cursor})
		}
		rows, err := driver.ReadSpans(ctx, i.Driver, m.Key, spans)
		if err != nil || len(rows) == 0 || rows[0].Through == "" || len(rows) == 3 && (uint64(len(rows[1].Records)) != seg.SeqEnd-seg.SeqStart || rows[2].Through != rows[0].Through || rows[2].Fingerprint != rows[0].Fingerprint || len(rows[1].Records)+len(rows[2].Records) != len(rows[0].Records)) {
			proof.Close()
			return nil
		}
		arrival, err := s.index.SegmentArrival(ctx, seg)
		target, ok := i.Driver.(driver.PrefixTarget)
		if err != nil || !ok || len(rows[0].Records) == 0 || rows[0].Records[0].ID != arrival.MessageID || arrival.TargetStart.Cursor != seg.After || arrival.TargetStart.Branch != seg.Tail.Branch || !s.verifyPrefix(ctx, target, arrival.TransferPlan, arrival.Receipt, driver.Receipt{State: driver.Accepted, AckID: arrival.Receipt, TurnID: arrival.Receipt, MessageID: arrival.MessageID}) {
			proof.Close()
			return nil
		}
		ev.progress.Tail = catalog.Boundary{Branch: seg.Tail.Branch, Cursor: rows[0].Through, Fingerprint: rows[0].Fingerprint}
		ev.progress.SeqEnd = seg.SeqStart + uint64(len(rows[0].Records))
	}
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
		if ev.seg.Key.Kind == "pi" {
			out = ev.outcomes[op.ID]
		}
		if op.State == "accepted" && out == driver.NoTurnEvidence {
			continue
		}
		if ev.proof.Check() != nil {
			break
		}
		var n catalog.Operation
		var err error
		if ev.seg.ID == "" {
			n, err = s.index.ResolveTurn(ctx, ev.seg.Key, op, out)
		} else {
			n, err = s.index.ResolveSegmentTurn(ctx, ev.owner, ev.seg, ev.progress, op, out)
		}
		if err == nil {
			ev.seg = ev.progress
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
