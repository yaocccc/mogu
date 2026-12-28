package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

// A readable idle branch discharges the fence, but only a whole terminal
// run aligned with distinct submissions can improve on interrupted.
func (s *Server) inspectBranchRun(ctx context.Context, p branchProof, ev *idleTurnEvidence) bool {
	for _, op := range ev.ops {
		if op.State == "accepted" {
			ev.outcomes[op.ID] = driver.TurnInterrupted
		}
	}
	// Align against dispatches, never the shrinking set of writable rows.
	ops, err := s.index.BranchWindow(ctx, ev.ops[0].LogicalID)
	if err != nil {
		return false
	}
	if len(ops) == 0 {
		// Even an interrupted fallback requires a strictly readable branch.
		_, _, _, err := p.BranchEvidence()
		return err == nil
	}
	var lookupErr error
	verify := func(i int, text string) bool {
		// Text can contradict a pairing, never select one. Native history
		// omits the handoff flag and any speed discarded on steer admission.
		op := ops[i]
		speeds := []string{""}
		if op.Intent == "steer" {
			speeds = append(speeds, routeSpeedLevels...)
		}
		v := proto.SubmitParams{OperationID: op.ID, RouteID: op.Route, Thinking: op.Thinking, Text: text}
		for _, speed := range speeds {
			v.Speed = speed
			for _, handoff := range []bool{false, true} {
				v.Handoff = handoff
				_, err := s.index.LookupSubmission(ctx, op, marshal(v))
				if !errors.Is(err, catalog.ErrConflict) {
					lookupErr = err
					return err == nil
				}
			}
		}
		return false
	}
	out, terminal, users, err := p.BranchRun(ops[0].EvidenceAfter, len(ops), verify)
	if err != nil || lookupErr != nil {
		return false
	}
	if out == driver.NoTurnEvidence || terminal > time.Now().UnixMilli() || len(users) == 0 {
		return true
	}
	var last int64
	for i, stamp := range users {
		op := ops[i]
		if op.EvidenceAfter <= 0 || stamp < op.EvidenceAfter || stamp < last || stamp > terminal || i > 0 && op.Intent != "steer" {
			return true
		}
		last = stamp
	}
	// With fewer users than candidates, don't award a slot that a later
	// dispatch could equally have consumed.
	for _, op := range ops[len(users):] {
		if op.EvidenceAfter <= last {
			return true
		}
	}
	for _, op := range ops[:len(users)] {
		if _, candidate := ev.outcomes[op.ID]; candidate {
			ev.outcomes[op.ID] = out
		}
	}
	return true
}
