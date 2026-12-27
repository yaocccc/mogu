package catalog

import (
	"errors"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
	"testing"
)

func TestResolvePiTailReleasesOnlyAcknowledged(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	m := native("scope", "bound", "/project")
	m.Key.Kind = "pi"
	l := observe(t, s, "p", m)
	op := Operation{ID: "lost", LogicalID: l.ID, Kind: "submit", Route: "route", Intent: "next"}
	require.NoError(t, s.FenceSettings(ctx, l.ID, m.Key))
	require.NoError(t, s.ConfirmSettings(ctx, l.ID, m.Key, op.Route, "high"))
	stageTestTurn(t, s, op, "one", "")
	require.NoError(t, s.RecoverOperations(ctx))
	_, err := s.AcknowledgeOperation(ctx, op.ID)
	require.NoError(t, err)
	require.That(t, !s.SettingsVerified(ctx, l.ID, m.Key), "ignored tail fence")
	ack, err := s.Operation(ctx, op.ID)
	require.NoError(t, err)
	for _, out := range []driver.TurnOutcome{"accepted", "unexpected", "not a code"} {
		_, err = s.ResolveTurn(ctx, m.Key, ack, out)
		require.That(t, errors.Is(err, ErrConflict), out, err)
	}
	saved, err := s.ResolveTurn(ctx, m.Key, ack, driver.NoTurnEvidence)
	require.That(t, err == nil && saved == ack, saved, err)
	require.NoError(t, s.CheckTail(ctx, l.ID))
	require.That(t, s.SettingsVerified(ctx, l.ID, m.Key), "lost proof after resolving tail")
	old, fresh, err := s.RegisterOperation(ctx, op, []byte("one"))
	require.That(t, err == nil && !fresh && old.State == "acknowledged", old, fresh, err)
	op.ID = "new"
	_, fresh, err = s.RegisterOperation(ctx, op, []byte("two"))
	require.That(t, err == nil && fresh, fresh, err)
}

func TestBranchTailCannotSettleEarlierOperation(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	m := native("scope", "bound", "/project")
	m.Key.Kind = "pi"
	l := observe(t, s, "p", m)
	op := Operation{ID: "first", LogicalID: l.ID, Kind: "submit", Route: "route", Intent: "next"}
	stageTestTurn(t, s, op, "first", "opaque")
	require.NoError(t, s.RecoverOperations(ctx))
	old, err := s.Operation(ctx, op.ID)
	require.NoError(t, err)
	op.ID = "second"
	stageTestTurn(t, s, op, "second", "opaque")
	advanceTestOperation(t, s, op.ID, "accepted", "completed", "")
	_, err = s.ResolveTurn(ctx, m.Key, old, driver.TurnCompleted)
	require.That(t, errors.Is(err, ErrConflict), "later dispatch settled earlier operation", err)
	saved, err := s.Operation(ctx, old.ID)
	require.That(t, err == nil && saved == old, saved, err)
}

func TestResolvePiTail(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"completed", "turn_failed", "interrupted", "unavailable", "wrong_key"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			s := testStore(t, "")
			m := native("scope", "pi", "/project")
			m.Key.Kind = "pi"
			l, _ := recoverTestFences(t, s, m, "p", "submit", []testTurn{
				{"ack", "opaque"}, {"unknown", ""}, {"tail", "opaque"},
			})
			key := m.Key
			terminal, reason, out := "completed", "", driver.TurnCompleted
			eligible := true
			switch mode {
			case "turn_failed":
				terminal, reason, out = "failed", mode, driver.TurnFailed
			case "interrupted":
				terminal, reason, out = "failed", mode, driver.TurnInterrupted
			case "unavailable":
				eligible = false
				m.CWD = "/elsewhere"
				observe(t, s, "p", m)
			case "wrong_key":
				eligible = false
				key.ID = "wrong"
			}
			for i := range 2 {
				ops, e := s.TurnCandidates(ctx, l.ID)
				require.NoError(t, e)
				var resolved int
				for _, op := range ops {
					saved, e := s.ResolveTurn(ctx, key, op, out)
					if !eligible {
						require.That(t, e != nil, "unauthenticated commit", saved)
						continue
					}
					require.That(t, e == nil && saved.Receipt == op.Receipt && !(op.ID == "tail" && (saved.State != terminal || saved.Reason != reason)) && !(op.ID == "ack" && saved != op), saved, e)
					resolved++
				}
				require.That(t, (!eligible || i != 0 || resolved == 2) && (i != 1 || resolved == 0), i, resolved)
			}
			for _, id := range []string{"unknown", "ack", "tail"} {
				o, err := s.Operation(ctx, id)
				require.That(t, err == nil && !(id == "unknown" && o.State != "unknown") && !(id == "ack" && o.State != "acknowledged") && !(id == "tail" && !eligible && (o.State != "accepted" || o.Reason != "terminal_unknown")), o, err)
			}
			requireTestFence(t, s, "create", true)
			requireTestFence(t, s, "ack", !eligible)
			require.That(t, errors.Is(s.CheckTail(ctx, l.ID), ErrUnresolved), "unconfirmed unknown and create fence must still block")
		})
	}
}
