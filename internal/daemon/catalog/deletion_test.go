package catalog

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestDeleteAllHandoffRequiresTerminalOperation(t *testing.T) {
	for _, outcome := range []string{"completed", "failed", "unknown", "terminal_unknown"} {
		t.Run(outcome, func(t *testing.T) {
			ctx := t.Context()
			s := testStore(t, filepath.Join(t.TempDir(), "state"))
			id := observe(t, s, "first", native("codex", "a", "/project")).ID
			b := native("pi", "b", "/project")
			if err := s.Claim(ctx, id, "other", b); err != nil {
				t.Fatal(err)
			}
			p := planFor(t, s, id, "one", b.Key, "p10", "", 10)
			blocked := func() {
				t.Helper()
				ms, err := s.Members(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				if err := s.CheckDeleteAll(ctx, id, ms); !errors.Is(err, ErrUnresolved) {
					t.Fatal("expected deletion fence", err)
				}
			}
			if err := s.BeginTransfer(ctx, p); err != nil {
				t.Fatal(err)
			}
			blocked()
			if outcome == "unknown" {
				if err := s.FailTransfer(ctx, "one", false, "lost_ack"); err != nil {
					t.Fatal(err)
				}
				blocked()
				return
			}
			if err := s.CommitHandoff(ctx, "one", b.Key, proof(p).Receipt, ""); err != nil {
				t.Fatal(err)
			}
			blocked()
			if outcome == "terminal_unknown" {
				if err := s.RecoverOperations(ctx); err != nil {
					t.Fatal(err)
				}
				blocked()
				if _, err := s.AcknowledgeOperation(ctx, "one"); err != nil {
					t.Fatal(err)
				}
				blocked()
				return
			}
			if _, err := s.AdvanceOperation(ctx, "one", "accepted", outcome, "", ""); err != nil {
				t.Fatal(err)
			}
			ms, err := s.Members(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.CheckDeleteAll(ctx, id, ms); err != nil {
				t.Fatal(err)
			}
			if err := s.CheckTail(ctx, id); !errors.Is(err, ErrUnresolved) {
				t.Fatal("unverified history must still block writes", err)
			}
		})
	}
}
