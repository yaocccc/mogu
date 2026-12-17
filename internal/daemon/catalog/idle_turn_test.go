package catalog

import (
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

type testTurn struct{ id, receipt string }

func recoverTestFences(t *testing.T, s *Store, m driver.Metadata, instance, kind string, turns []testTurn) (Logical, Operation) {
	t.Helper()
	ctx := t.Context()
	d, err := s.BeginCreate(ctx, Intent{OperationID: "create", Instance: instance, Namespace: m.Key.Namespace, Kind: m.Key.Kind, CWD: m.CWD})
	require.NoError(t, err)
	l, err := s.CommitCreate(ctx, "create", instance, m)
	require.That(t, err == nil && d.ID == l.ID, err)
	l, err = s.SelectRoute(ctx, l.ID, "route", "", 0)
	require.NoError(t, err)
	for _, turn := range turns {
		op := Operation{ID: turn.id, LogicalID: l.ID, Kind: kind, Route: "route", Intent: "next", Version: l.SelectionVersion}
		stageTestTurn(t, s, op, turn.id, turn.receipt)
	}
	require.NoError(t, s.RecoverOperations(ctx))
	ack, err := s.AcknowledgeOperation(ctx, "ack")
	require.NoError(t, err)
	// Include an old schema's create fence: it has no submit-tail semantics.
	_, err = s.db.Exec(`INSERT INTO tail_fences VALUES(?,'create')`, l.ID)
	require.NoError(t, err)
	return l, ack
}

func requireTestFence(t *testing.T, s *Store, id string, want bool) {
	t.Helper()
	var n int
	err := s.db.QueryRow(`SELECT count(*) FROM tail_fences WHERE operation_id=?`, id).Scan(&n)
	require.That(t, err == nil && (n == 1) == want, id, n, err)
}

// Only an acknowledged submit fence can be discharged without a matching
// turn. Unknown operations and create fences remain business barriers.
func TestReconcileIdleTurnFences(t *testing.T) {
	for _, mode := range []string{"single", "multi", "transfer"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			s := testStore(t, "")
			m := native("scope", "thread", "/project")
			m.Key.Kind = "codex"
			l, ack := recoverTestFences(t, s, m, "cx", "", []testTurn{
				{"ack", ""}, {"unknown", ""}, {"found", "found-turn"}, {"missing", "missing-turn"},
			})
			if mode == "multi" {
				require.NoError(t, s.Claim(ctx, l.ID, "other", native("scope2", "other", m.CWD)))
			}
			if mode == "transfer" {
				_, err := s.db.Exec(`INSERT INTO transfers VALUES('x',?,'found',?,0,0,'v','[]','[]','summary',0,x'00','','{}','unknown')`, l.ID, keyID(m.Key))
				require.NoError(t, err)
			}
			ops, err := s.TurnCandidates(ctx, l.ID)
			require.That(t, err == nil && len(ops) == 3, ops, err)
			for _, id := range []string{"missing", "ack", "found"} {
				op, err := s.Operation(ctx, id)
				require.NoError(t, err)
				out := driver.NoTurnEvidence
				if id == "found" {
					out = driver.TurnInProgress
				}
				_, err = s.ResolveTurn(ctx, m.Key, op, out)
				require.That(t, (err == nil) == (mode == "single" && id != "missing"), mode, id, err)
			}
			for _, id := range []string{"ack", "unknown", "found", "missing"} {
				op, err := s.Operation(ctx, id)
				require.NoError(t, err)
				switch id {
				case "ack":
					require.That(t, op == ack, "ack row changed", op, ack)
				case "unknown":
					require.That(t, op.State == "unknown", op)
				default:
					if id == "found" && mode == "single" {
						require.That(t, op.State == "failed" && op.Reason == "interrupted", op)
					} else if op.State != "accepted" || op.Reason != "terminal_unknown" {
						t.Fatal(op)
					}
				}
			}
			requireTestFence(t, s, "ack", mode != "single")
			requireTestFence(t, s, "create", true)
			require.That(t, errors.Is(s.CheckTail(ctx, l.ID), ErrUnresolved), "lost unresolved fence")
		})
	}
}
