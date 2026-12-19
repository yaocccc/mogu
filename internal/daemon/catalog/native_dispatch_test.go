package catalog

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestNativeDispatchRecovery(t *testing.T) {
	for _, stage := range []string{"queued", "send_attempting", "accepted"} {
		t.Run(stage, func(t *testing.T) {
			ctx := t.Context()
			dir := filepath.Join(t.TempDir(), "state")
			s := testStore(t, dir)
			from := observe(t, s, "one", native("one", "a", "/proj"))
			to := observe(t, s, "two", native("two", "b", "/proj"))
			req := Operation{ID: "request", LogicalID: from.ID, Kind: "submit", State: "queued", Route: "second", Intent: "next", LocalRoute: true}
			raw := []byte("private input")
			op, fresh, err := s.RegisterOperation(ctx, req, raw)
			require.That(t, fresh && err == nil, err)
			// The entire batch rolls back if another caller has cancelled a member.
			missing := op
			missing.ID = "cancelled"
			require.That(t, s.Redirect(ctx, from.ID, to.ID, []Operation{op, missing}) != nil, "partial redirect")
			require.NoError(t, s.Redirect(ctx, from.ID, to.ID, []Operation{op}))
			if stage != "queued" {
				advanceTestOperation(t, s, op.ID, "queued", "send_attempting", "")
			}
			if stage == "accepted" {
				advanceTestOperation(t, s, op.ID, "send_attempting", "accepted", "receipt")
			}
			s = recoverTestStore(t, s, dir)
			old, fresh, err := s.RegisterOperation(ctx, req, raw)
			want := map[string]string{"queued": "interrupted_unsent", "send_attempting": "unknown", "accepted": "accepted"}[stage]
			require.That(t, err == nil && !fresh && old.LogicalID == to.ID && old.OriginID == from.ID && old.State == want, old, err)
			if stage == "accepted" {
				require.That(t, old.Receipt == "receipt" && old.Reason == "terminal_unknown", old)
			}
			require.NoError(t, s.CheckTail(ctx, from.ID))
			require.That(t, errors.Is(s.CheckTail(ctx, to.ID), ErrUnresolved) == (stage != "queued"), "wrong owner fenced")
			req.LogicalID = to.ID
			_, _, err = s.RegisterOperation(ctx, req, raw)
			require.That(t, errors.Is(err, ErrConflict), "operation rebound", err)
			for _, name := range []string{"segments", "transfers", "turn_targets"} {
				var n int
				require.NoError(t, s.db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name=?", name).Scan(&n))
				require.That(t, n == 0, name, n)
			}
		})
	}
}
