package catalog

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestDeleteAllHandoffRequiresTerminalOperation(t *testing.T) {
	for _, outcome := range []string{"completed", "failed", "unknown", "terminal_unknown"} {
		t.Run(outcome, func(t *testing.T) {
			ctx := t.Context()
			s := testStore(t, filepath.Join(t.TempDir(), "state"))
			id := observe(t, s, "first", native("codex", "a", "/project")).ID
			b := native("pi", "b", "/project")
			require.NoError(t, s.Claim(ctx, id, "other", b))
			p := planFor(t, s, id, "one", b.Key, "p10", "", 10)
			blocked := func() {
				t.Helper()
				ms, err := s.Members(ctx, id)
				require.NoError(t, err)
				if err := s.CheckDeleteAll(ctx, id, ms); !errors.Is(err, ErrUnresolved) {
					t.Fatal("expected deletion fence", err)
				}
			}
			require.NoError(t, s.BeginTransfer(ctx, p))
			blocked()
			if outcome == "unknown" {
				require.NoError(t, s.FailTransfer(ctx, "one", false, "lost_ack"))
				blocked()
				return
			}
			require.NoError(t, s.CommitHandoff(ctx, "one", b.Key, proof(p).Receipt, ""))
			blocked()
			if outcome == "terminal_unknown" {
				require.NoError(t, s.RecoverOperations(ctx))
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
			require.NoError(t, err)
			require.NoError(t, s.CheckDeleteAll(ctx, id, ms))
			if err := s.CheckTail(ctx, id); !errors.Is(err, ErrUnresolved) {
				t.Fatal("unverified history must still block writes", err)
			}
		})
	}
}
