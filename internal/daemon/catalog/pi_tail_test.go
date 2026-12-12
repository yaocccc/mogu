package catalog

import (
	"errors"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"testing"
)

func TestResolvePiTailReleasesOnlyAcknowledged(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	m := native("scope", "bound", "/project")
	m.Key.Kind = "pi"
	l := observe(t, s, "p", m)
	l, err := s.SelectRoute(ctx, l.ID, "route", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	op := Operation{ID: "lost", LogicalID: l.ID, Kind: "submit", Route: "route", Intent: "next", Version: l.SelectionVersion}
	if _, _, err = s.RegisterOperation(ctx, op, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AdvanceOperation(ctx, op.ID, "registered", "send_attempting", "", ""); err != nil {
		t.Fatal(err)
	}
	if err = s.RecoverOperations(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AcknowledgeOperation(ctx, op.ID); err != nil {
		t.Fatal(err)
	}
	ack, err := s.Operation(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []driver.TurnOutcome{"accepted", "unexpected", "not a code"} {
		if _, err = s.ResolveTurn(ctx, m.Key, ack, out); !errors.Is(err, ErrConflict) {
			t.Fatal(out, err)
		}
	}
	if saved, err := s.ResolveTurn(ctx, m.Key, ack, driver.NoTurnEvidence); err != nil || saved != ack {
		t.Fatal(saved, err)
	}
	if err = s.CheckTail(ctx, l.ID); err != nil {
		t.Fatal(err)
	}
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
			if err != nil {
				t.Fatal(err)
			}
			l, err := s.CommitCreate(ctx, "create", "p", m)
			if err != nil || d.ID != l.ID {
				t.Fatal(err)
			}
			l, err = s.SelectRoute(ctx, l.ID, "route", "", 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"tail", "ack", "unknown"} {
				_, _, err = s.RegisterOperation(ctx, Operation{ID: id, LogicalID: l.ID, Kind: "submit", Route: "route", Intent: "next", Version: l.SelectionVersion}, []byte(id))
				if err != nil {
					t.Fatal(err)
				}
				if _, err = s.AdvanceOperation(ctx, id, "registered", "send_attempting", "", ""); err != nil {
					t.Fatal(err)
				}
				if id != "unknown" {
					if _, err = s.AdvanceOperation(ctx, id, "send_attempting", "accepted", "opaque", ""); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err = s.RecoverOperations(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err = s.AcknowledgeOperation(ctx, "ack"); err != nil {
				t.Fatal(err)
			}
			// Include an old schema's create fence: it has no submit-tail semantics.
			if _, err = s.db.Exec(`INSERT INTO tail_fences VALUES(?,'create')`, l.ID); err != nil {
				t.Fatal(err)
			}
			key := m.Key
			terminal, reason := "completed", ""
			eligible := true
			switch mode {
			case "turn_failed", "interrupted":
				terminal, reason = "failed", mode
			case "multi":
				eligible = false
				if err = s.Claim(ctx, l.ID, "other", native("elsewhere", "second", "/project")); err != nil {
					t.Fatal(err)
				}
			case "transfer":
				eligible = false
				if _, err = s.db.Exec(`INSERT INTO transfers VALUES('transfer',?,'tail',?,0,0,'v','[]','[]','summary',0,x'00','','{}','unknown')`, l.ID, keyID(key)); err != nil {
					t.Fatal(err)
				}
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
			g, e := s.OpenSegment(ctx, l.ID)
			if e != nil {
				t.Fatal(e)
			}
			g.Key = key
			for i := 0; i < 2; i++ {
				ops, e := s.SegmentTurnCandidates(ctx, g)
				if e != nil {
					t.Fatal(e)
				}
				var resolved int
				for _, op := range ops {
					saved, e := s.ResolveSegmentTurn(ctx, "p", g, g, op, out)
					if !eligible {
						if e == nil {
							t.Fatal("unauthenticated commit", saved)
						}
						continue
					}
					if e != nil || saved.Receipt != op.Receipt || op.ID == "tail" && (saved.State != terminal || saved.Reason != reason) || op.ID == "ack" && saved != op {
						t.Fatal(saved, e)
					}
					resolved++
				}
				if eligible && i == 0 && resolved != 2 || i == 1 && resolved != 0 {
					t.Fatal(i, resolved)
				}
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
			if !errors.Is(s.CheckTail(ctx, l.ID), ErrUnresolved) {
				t.Fatal("unconfirmed unknown and create fence must still block")
			}
		})
	}
}
