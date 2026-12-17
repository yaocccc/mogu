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
	l, err := s.SelectRoute(ctx, l.ID, "route", "", 0)
	require.NoError(t, err)
	op := Operation{ID: "lost", LogicalID: l.ID, Kind: "submit", Route: "route", Intent: "next", Version: l.SelectionVersion}
	stageTestTurn(t, s, op, "one", "")
	require.NoError(t, s.RecoverOperations(ctx))
	_, err = s.AcknowledgeOperation(ctx, op.ID)
	require.NoError(t, err)
	ack, err := s.Operation(ctx, op.ID)
	require.NoError(t, err)
	for _, out := range []driver.TurnOutcome{"accepted", "unexpected", "not a code"} {
		_, err = s.ResolveTurn(ctx, m.Key, ack, out)
		require.That(t, errors.Is(err, ErrConflict), out, err)
	}
	saved, err := s.ResolveTurn(ctx, m.Key, ack, driver.NoTurnEvidence)
	require.That(t, err == nil && saved == ack, saved, err)
	require.NoError(t, s.CheckTail(ctx, l.ID))
	old, fresh, err := s.RegisterOperation(ctx, op, []byte("one"))
	require.That(t, err == nil && !fresh && old.State == "acknowledged", old, fresh, err)
	op.ID = "new"
	_, fresh, err = s.RegisterOperation(ctx, op, []byte("two"))
	require.That(t, err == nil && fresh, fresh, err)
}
func TestResolvePiTail(t *testing.T) {
	for _, mode := range []string{"completed", "turn_failed", "interrupted", "multi", "transfer", "wrong_key"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			s := testStore(t, "")
			m := native("scope", "pi", "/project")
			m.Key.Kind = "pi"
			l, _ := recoverTestFences(t, s, m, "p", "submit", []testTurn{
				{"tail", "opaque"}, {"ack", "opaque"}, {"unknown", ""},
			})
			key := m.Key
			terminal, reason, out := "completed", "", driver.TurnCompleted
			eligible := true
			switch mode {
			case "turn_failed":
				terminal, reason, out = "failed", mode, driver.TurnFailed
			case "interrupted":
				terminal, reason, out = "failed", mode, driver.TurnInterrupted
			case "multi":
				eligible = false
				require.NoError(t, s.Claim(ctx, l.ID, "other", native("elsewhere", "second", "/project")))
			case "transfer":
				eligible = false
				_, err := s.db.Exec(`INSERT INTO transfers VALUES('transfer',?,'tail',?,0,0,'v','[]','[]','summary',0,x'00','','{}','unknown')`, l.ID, keyID(key))
				require.NoError(t, err)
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
