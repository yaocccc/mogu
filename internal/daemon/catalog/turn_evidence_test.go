package catalog

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func TestResolveReceiptedTurn(t *testing.T) {
	for _, out := range []driver.TurnOutcome{driver.TurnFailed, driver.TurnInterrupted, driver.TurnCompleted} {
		t.Run(string(out), func(t *testing.T) {
			s := testStore(t, "")
			ctx := t.Context()
			m := native("scope", "thread", "/project")
			m.Key.Kind = "codex"
			l := observe(t, s, "cx", m)
			l, e := s.SelectRoute(ctx, l.ID, "route", "", 0)
			if e != nil {
				t.Fatal(e)
			}
			op := Operation{ID: "sent", LogicalID: l.ID, Route: "route", Intent: "next", Version: l.SelectionVersion}
			if _, _, e = s.RegisterOperation(ctx, op, []byte("input")); e != nil {
				t.Fatal(e)
			}
			for _, pair := range [][3]string{{"registered", "send_attempting", ""}, {"send_attempting", "accepted", "turn"}} {
				if _, e = s.AdvanceOperation(ctx, op.ID, pair[0], pair[1], pair[2], ""); e != nil {
					t.Fatal(e)
				}
			}
			if e = s.RecoverOperations(ctx); e != nil {
				t.Fatal(e)
			}
			ops, e := s.TurnCandidates(ctx, l.ID)
			if e != nil || len(ops) != 1 {
				t.Fatal(ops, e)
			}
			wrong := ops[0]
			wrong.Receipt = "other"
			if _, e = s.ResolveTurn(ctx, m.Key, wrong, out); e == nil {
				t.Fatal("wrong turn matched")
			}
			key := m.Key
			key.ID = "other"
			if _, e = s.ResolveTurn(ctx, key, ops[0], out); e == nil {
				t.Fatal("wrong member matched")
			}
			n, e := s.ResolveTurn(ctx, m.Key, ops[0], out)
			if e != nil || n.Receipt != "turn" || n.State == "accepted" || out == driver.TurnInterrupted && n.Reason != "interrupted" || out == driver.TurnFailed && n.Reason != "turn_failed" {
				t.Fatal(n, e)
			}
			if e = s.CheckTail(ctx, l.ID); e != nil {
				t.Fatal(e)
			}
		})
	}
}
