package catalog

import (
	"errors"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

// Only an acknowledged submit fence can be discharged without a matching
// turn. Unknown operations and create fences remain business barriers.
func TestReconcileIdleTurnFences(t *testing.T) {
	for _, mode := range []string{"single", "multi", "transfer"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			s := testStore(t, "")
			m := native("scope", "thread", "/project")
			m.Key.Kind = "codex"
			_, err := s.BeginCreate(ctx, Intent{OperationID: "create", Instance: "cx", Namespace: m.Key.Namespace, Kind: "codex", CWD: m.CWD})
			require.NoError(t, err)
			l, err := s.CommitCreate(ctx, "create", "cx", m)
			require.NoError(t, err)
			l, err = s.SelectRoute(ctx, l.ID, "route", "", 0)
			require.NoError(t, err)
			for _, id := range []string{"ack", "unknown", "found", "missing"} {
				_, _, err = s.RegisterOperation(ctx, Operation{ID: id, LogicalID: l.ID, Route: "route", Intent: "next", Version: l.SelectionVersion}, []byte(id))
				require.NoError(t, err)
				if _, err = s.AdvanceOperation(ctx, id, "registered", "send_attempting", "", ""); err != nil {
					t.Fatal(err)
				}
				if id == "found" || id == "missing" {
					if _, err = s.AdvanceOperation(ctx, id, "send_attempting", "accepted", id+"-turn", ""); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err = s.RecoverOperations(ctx); err != nil {
				t.Fatal(err)
			}
			ack, err := s.AcknowledgeOperation(ctx, "ack")
			require.NoError(t, err)
			if _, err = s.db.Exec(`INSERT INTO tail_fences VALUES(?,'create')`, l.ID); err != nil {
				t.Fatal(err)
			}
			if mode == "multi" {
				if err = s.Claim(ctx, l.ID, "other", native("scope2", "other", m.CWD)); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "transfer" {
				if _, err = s.db.Exec(`INSERT INTO transfers VALUES('x',?,'found',?,0,0,'v','[]','[]','summary',0,x'00','','{}','unknown')`, l.ID, keyID(m.Key)); err != nil {
					t.Fatal(err)
				}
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
			for _, id := range []string{"ack", "create"} {
				var n int
				if err := s.db.QueryRow(`SELECT count(*) FROM tail_fences WHERE operation_id=?`, id).Scan(&n); err != nil || (n == 1) != (id == "create" || mode != "single") {
					t.Fatal(id, n, err)
				}
			}
			require.That(t, errors.Is(s.CheckTail(ctx, l.ID), ErrUnresolved), "lost unresolved fence")
		})
	}
}
