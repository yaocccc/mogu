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
	_, _, err = s.RegisterOperation(ctx, op, []byte("one"))
	require.NoError(t, err)
	_, err = s.AdvanceOperation(ctx, op.ID, "registered", "send_attempting", "", "")
	require.NoError(t, err)
	err = s.RecoverOperations(ctx)
	require.NoError(t, err)
	_, err = s.AcknowledgeOperation(ctx, op.ID)
	require.NoError(t, err)
	ack, err := s.Operation(ctx, op.ID)
	require.NoError(t, err)
	for _, out := range []driver.TurnOutcome{"accepted", "unexpected", "not a code"} {
		if _, err = s.ResolveTurn(ctx, m.Key, ack, out); !errors.Is(err, ErrConflict) {
			t.Fatal(out, err)
		}
	}
	if saved, err := s.ResolveTurn(ctx, m.Key, ack, driver.NoTurnEvidence); err != nil || saved != ack {
		t.Fatal(saved, err)
	}
	require.NoError(t, s.CheckTail(ctx, l.ID))
	if old, fresh, err := s.RegisterOperation(ctx, op, []byte("one")); err != nil || fresh || old.State != "acknowledged" {
		t.Fatal(old, fresh, err)
	}
	op.ID = "new"
	if _, fresh, err := s.RegisterOperation(ctx, op, []byte("two")); err != nil || !fresh {
		t.Fatal(fresh, err)
	}
}
func TestResolvePiTail(t *testing.T) {
	for _, mode := range []string{"completed", "turn_failed", "interrupted", "multi", "transfer", "wrong_key"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			s := testStore(t, "")
			m := native("scope", "pi", "/project")
			m.Key.Kind = "pi"
			d, err := s.BeginCreate(ctx, Intent{OperationID: "create", Instance: "p", Namespace: m.Key.Namespace, Kind: "pi", CWD: m.CWD})
			require.NoError(t, err)
			l, err := s.CommitCreate(ctx, "create", "p", m)
			require.That(t, err == nil && d.ID == l.ID, err)
			l, err = s.SelectRoute(ctx, l.ID, "route", "", 0)
			require.NoError(t, err)
			for _, id := range []string{"tail", "ack", "unknown"} {
				_, _, err = s.RegisterOperation(ctx, Operation{ID: id, LogicalID: l.ID, Kind: "submit", Route: "route", Intent: "next", Version: l.SelectionVersion}, []byte(id))
				require.NoError(t, err)
				_, err = s.AdvanceOperation(ctx, id, "registered", "send_attempting", "", "")
				require.NoError(t, err)
				if id != "unknown" {
					_, err = s.AdvanceOperation(ctx, id, "send_attempting", "accepted", "opaque", "")
					require.NoError(t, err)
				}
			}
			err = s.RecoverOperations(ctx)
			require.NoError(t, err)
			_, err = s.AcknowledgeOperation(ctx, "ack")
			require.NoError(t, err)
			// Include an old schema's create fence: it has no submit-tail semantics.
			_, err = s.db.Exec(`INSERT INTO tail_fences VALUES(?,'create')`, l.ID)
			require.NoError(t, err)
			key := m.Key
			terminal, reason := "completed", ""
			eligible := true
			switch mode {
			case "turn_failed", "interrupted":
				terminal, reason = "failed", mode
			case "multi":
				eligible = false
				err = s.Claim(ctx, l.ID, "other", native("elsewhere", "second", "/project"))
				require.NoError(t, err)
			case "transfer":
				eligible = false
				_, err = s.db.Exec(`INSERT INTO transfers VALUES('transfer',?,'tail',?,0,0,'v','[]','[]','summary',0,x'00','','{}','unknown')`, l.ID, keyID(key))
				require.NoError(t, err)
			case "wrong_key":
				eligible = false
				key.ID = "wrong"
			}
			out := driver.TurnCompleted
			if terminal == "failed" {
				out = driver.TurnFailed
				if reason == "interrupted" {
					out = driver.TurnInterrupted
				}
			}

			for i := 0; i < 2; i++ {
				ops, e := s.TurnCandidates(ctx, l.ID)
				require.NoError(t, e)
				var resolved int
				for _, op := range ops {
					saved, e := s.ResolveTurn(ctx, key, op, out)
					if !eligible {
						require.That(t, e != nil, "unauthenticated commit", saved)
						continue
					}
					if e != nil || saved.Receipt != op.Receipt || op.ID == "tail" && (saved.State != terminal || saved.Reason != reason) || op.ID == "ack" && saved != op {
						t.Fatal(saved, e)
					}
					resolved++
				}
				require.That(t, (!eligible || i != 0 || resolved == 2) && (i != 1 || resolved == 0), i, resolved)
			}
			for _, id := range []string{"unknown", "ack", "tail"} {
				o, err := s.Operation(ctx, id)
				if err != nil || id == "unknown" && o.State != "unknown" || id == "ack" && o.State != "acknowledged" || id == "tail" && !eligible && (o.State != "accepted" || o.Reason != "terminal_unknown") {
					t.Fatal(o, err)
				}
			}
			for _, id := range []string{"create", "ack"} {
				var n int
				if err := s.db.QueryRow(`SELECT count(*) FROM tail_fences WHERE operation_id=?`, id).Scan(&n); err != nil || (n == 1) != (id == "create" || !eligible) {
					t.Fatal(id, n, err)
				}
			}
			require.That(t, errors.Is(s.CheckTail(ctx, l.ID), ErrUnresolved), "unconfirmed unknown and create fence must still block")
		})
	}
}
