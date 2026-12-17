package catalog

import (
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

// Gather a valid observation, then alter one of its durable preconditions.
// Neither the checkpoint nor a different acknowledged fence may be consumed.
func TestSegmentTurnRechecksOwnershipAndBarriers(t *testing.T) {
	for _, mode := range []string{"match", "old_segment", "receipt", "instance", "boundary", "transfer_unknown", "transfer_attempting", "create_fence", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			s := testStore(t, "")
			a, b := native("pi", "a", "/project"), native("cx", "b", "/project")
			a.Key.Kind = "pi"
			b.Key.Kind = "codex"
			l := observe(t, s, "first", a)
			require.NoError(t, s.Claim(ctx, l.ID, "cx", b))
			transferOK(t, s, planFor(t, s, l.ID, "handoff", b.Key, "p1", "", 1))
			g, err := s.OpenSegment(ctx, l.ID)
			require.NoError(t, err)
			l, err = s.Get(ctx, l.ID)
			require.NoError(t, err)
			for _, id := range []string{"mine", "other"} {
				op := Operation{ID: id, LogicalID: l.ID, Intent: "next", Route: l.SelectedRoute, Version: l.SelectionVersion}
				stageTestTurn(t, s, op, id, "turn-"+id)
			}
			require.NoError(t, s.RecoverOperations(ctx))
			_, err = s.AcknowledgeOperation(ctx, "other")
			require.NoError(t, err)
			op, err := s.Operation(ctx, "mine")
			require.NoError(t, err)
			candidates, err := s.SegmentTurnCandidates(ctx, g)
			require.That(t, err == nil && len(candidates) == 2 && slices.Contains(candidates, op), candidates, err)
			expect := g
			owner := "cx"
			switch mode {
			case "old_segment":
				_, err = s.db.Exec(`UPDATE turn_targets SET segment_id=? WHERE operation_id='mine'`, segmentList(t, s, l.ID)[0].ID)
			case "receipt":
				op.Receipt = "turn-other"
			case "instance":
				owner = "wrong"
			case "boundary":
				expect.After = "changed"
			case "transfer_unknown", "transfer_attempting":
				_, err = s.db.Exec(`UPDATE transfers SET result=? WHERE operation_id='handoff'`, mode[len("transfer_"):])
			case "unknown":
				_, err = s.db.Exec(`UPDATE operations SET stage='unknown' WHERE operation_id='other'`)
			case "create_fence":
				_, err = s.db.Exec(`UPDATE operations SET kind='create' WHERE operation_id='other'`)
			}
			require.NoError(t, err)
			progress := expect
			progress.Tail = boundary("b-tail")
			progress.SeqEnd += 2
			_, err = s.ResolveSegmentTurn(ctx, owner, expect, progress, op, driver.TurnCompleted)
			require.That(t, (err == nil) == (mode == "match"), mode, err)
			now, err := s.OpenSegment(ctx, l.ID)
			require.NoError(t, err)
			saved, err := s.Operation(ctx, "mine")
			require.NoError(t, err)
			requireTestFence(t, s, "other", true)
			if mode == "match" {
				require.That(t, now == progress && saved.State == "completed", mode, now, saved)
			} else {
				require.That(t, now == g && saved.State == "accepted", mode, now, saved)
			}
		})
	}
}
