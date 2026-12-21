package catalog

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

// An empty receipt leaves the dispatch in send_attempting for crash recovery.
func stageTestTurn(t *testing.T, s *Store, op Operation, input, receipt string) {
	t.Helper()
	ctx := t.Context()
	_, _, err := s.RegisterOperation(ctx, op, []byte(input))
	require.NoError(t, err)
	advanceTestOperation(t, s, op.ID, "registered", "send_attempting", "")
	if receipt != "" {
		advanceTestOperation(t, s, op.ID, "send_attempting", "accepted", receipt)
	}
}

func TestResolveReceiptedTurn(t *testing.T) {
	for _, out := range []driver.TurnOutcome{driver.TurnFailed, driver.TurnInterrupted, driver.TurnCompleted} {
		t.Run(string(out), func(t *testing.T) {
			s := testStore(t, "")
			ctx := t.Context()
			m := native("scope", "thread", "/project")
			m.Key.Kind = "codex"
			l := observe(t, s, "cx", m)
			l, e := s.SelectRoute(ctx, l.ID, "route", "", 0)
			require.NoError(t, e)
			op := Operation{ID: "sent", LogicalID: l.ID, Route: "route", Intent: "next", Version: l.SelectionVersion}
			stageTestTurn(t, s, op, "input", "turn")
			require.NoError(t, s.RecoverOperations(ctx))
			ops, e := s.TurnCandidates(ctx, l.ID)
			require.That(t, e == nil && len(ops) == 1, ops, e)
			wrong := ops[0]
			wrong.Receipt = "other"
			_, e = s.ResolveTurn(ctx, m.Key, wrong, out)
			require.That(t, e != nil, "wrong turn matched")
			key := m.Key
			key.ID = "other"
			_, e = s.ResolveTurn(ctx, key, ops[0], out)
			require.That(t, e != nil, "wrong member matched")
			n, e := s.ResolveTurn(ctx, m.Key, ops[0], out)
			require.That(t, e == nil && n.Receipt == "turn" && n.State != "accepted" && !(out == driver.TurnInterrupted && n.Reason != "interrupted") && !(out == driver.TurnFailed && n.Reason != "turn_failed"), n, e)
			require.NoError(t, s.CheckTail(ctx, l.ID))
		})
	}
}

func TestAcceptedTurnWithoutReceipt(t *testing.T) {
	for _, kind := range []string{"codex", "pi"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			s := testStore(t, "")
			m := native("scope", "thread", "/project")
			m.Key.Kind = kind
			l := observe(t, s, "one", m)
			l, err := s.SelectRoute(ctx, l.ID, "route", "", 0)
			require.NoError(t, err)
			op := Operation{ID: "sent", LogicalID: l.ID, Route: "route", Intent: "next", Version: l.SelectionVersion}
			stageTestTurn(t, s, op, "input", "")
			advanceTestOperation(t, s, op.ID, "send_attempting", "accepted", "")
			require.NoError(t, s.RecoverOperations(ctx))
			ops, err := s.TurnCandidates(ctx, l.ID)
			require.That(t, err == nil && len(ops) == 1 && ops[0].Receipt == "", ops, err)
			_, err = s.ResolveTurn(ctx, m.Key, ops[0], driver.TurnCompleted)
			if kind == "pi" {
				require.NoError(t, err) // branch proof addresses the operation, not a turn ID
			} else {
				require.That(t, err != nil && s.CheckTail(ctx, l.ID) != nil, "settled without native receipt", err)
			}
		})
	}
}
