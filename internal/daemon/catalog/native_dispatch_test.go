package catalog

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestNativeDispatchRecovery(t *testing.T) {
	for _, stage := range []string{"registered", "send_attempting", "accepted"} {
		t.Run(stage, func(t *testing.T) {
			ctx := t.Context()
			dir := filepath.Join(t.TempDir(), "state")
			s := testStore(t, dir)
			from := observe(t, s, "one", native("one", "a", "/proj"))
			other := observe(t, s, "two", native("two", "b", "/proj"))
			req := Operation{ID: "request", LogicalID: from.ID, Kind: "submit", State: "registered", Route: "first", Intent: "next"}
			raw := []byte("private input")
			op, fresh, err := s.RegisterOperation(ctx, req, raw)
			require.That(t, fresh && err == nil, err)
			if stage != "registered" {
				advanceTestOperation(t, s, op.ID, "registered", "send_attempting", "")
			}
			if stage == "accepted" {
				advanceTestOperation(t, s, op.ID, "send_attempting", "accepted", "receipt")
			}
			s = recoverTestStore(t, s, dir)
			old, fresh, err := s.RegisterOperation(ctx, req, raw)
			want := map[string]string{"registered": "interrupted_unsent", "send_attempting": "unknown", "accepted": "accepted"}[stage]
			require.That(t, err == nil && !fresh && old.LogicalID == from.ID && old.State == want, old, err)
			if stage == "accepted" {
				require.That(t, old.Receipt == "receipt" && old.Reason == "terminal_unknown", old)
			}
			require.NoError(t, s.CheckTail(ctx, other.ID))
			require.That(t, errors.Is(s.CheckTail(ctx, from.ID), ErrUnresolved) == (stage != "registered"), "wrong owner fenced")
			req.LogicalID = other.ID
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
