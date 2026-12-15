package catalog

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestNativeDispatchUpgradeKeepsLegacyTimeline(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	s := testStore(t, dir)
	a, b := native("one", "old", "/proj"), native("two", "later", "/proj")
	l := observe(t, s, "one", a)
	require.NoError(t, s.Claim(ctx, l.ID, "two", b))
	transferOK(t, s, planFor(t, s, l.ID, "old-op", b.Key, "tail", "", 2))
	before := segmentList(t, s, l.ID)
	old, err := s.Transfers(ctx, l.ID)
	require.NoError(t, err)
	_, err = s.db.Exec(restoreV8 + "DROP TABLE native_dispatch; PRAGMA user_version=7")
	require.NoError(t, err)
	require.NoError(t, s.Close())
	s = testStore(t, dir)
	backups, err := filepath.Glob(filepath.Join(dir, "sessions", "backup-v7-*.sqlite"))
	require.That(t, err == nil && len(backups) == 1, backups, err)
	after, err := s.Transfers(ctx, l.ID)
	require.That(t, err == nil && reflect.DeepEqual(before, segmentList(t, s, l.ID)) && reflect.DeepEqual(old, after), err)
	op, err := s.Operation(ctx, "old-op")
	require.That(t, err == nil && op.State == "completed" && op.LogicalID == l.ID && op.OriginID == "", op, err)
	fresh := observe(t, s, "one", native("one", "new", "/proj"))
	gs, err := s.Segments(ctx, fresh.ID)
	require.That(t, err == nil && len(gs) == 0 && fresh.ID != l.ID, gs, err)
}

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
				_, err = s.AdvanceOperation(ctx, op.ID, "queued", "send_attempting", "", "")
				require.NoError(t, err)
			}
			if stage == "accepted" {
				_, err = s.AdvanceOperation(ctx, op.ID, "send_attempting", "accepted", "receipt", "")
				require.NoError(t, err)
			}
			require.NoError(t, s.Close())
			s = testStore(t, dir)
			require.NoError(t, s.RecoverOperations(ctx))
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
				require.NoError(t, s.db.QueryRow("SELECT count(*) FROM "+name).Scan(&n))
				require.That(t, n == 0, name, n)
			}
		})
	}
}
