package catalog

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestBranchWindowBoundaries(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	m := native("scope", "thread", "/project")
	m.Key.Kind = "pi"
	l := observe(t, s, "p", m)
	add := func(id, kind, stage string, dispatched any) {
		t.Helper()
		_, err := s.db.Exec(`INSERT INTO operations(operation_id,logical_id,kind,stage,dispatched_at,created,updated,request_digest)
			VALUES(?,?,?,?,?,1,1,zeroblob(32))`, id, l.ID, "submit:"+kind, stage, dispatched)
		require.NoError(t, err)
	}
	check := func(n int) []Operation {
		t.Helper()
		ops, err := s.BranchWindow(ctx, l.ID)
		require.NoError(t, err)
		require.Thatf(t, len(ops) == n, "got %d slots, want %d", len(ops), n)
		return ops
	}
	add("orphan", "steer", "accepted", 1)
	check(0)
	add("root", "next", "completed", 2)
	add("rejected", "next", "not_delivered", 3)
	add("unsent", "steer", "interrupted_unsent", nil)
	add("legacy", "next", "accepted", nil)
	ops := check(2)
	require.That(t, ops[0].ID == "root" && ops[1].ID == "legacy" && ops[1].EvidenceAfter == 1, ops)
	add("fresh", "next", "accepted", 4)
	_, err := s.db.Exec(`WITH RECURSIVE slots(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM slots WHERE i<?)
		INSERT INTO operations(operation_id,logical_id,kind,stage,dispatched_at,created,updated,request_digest)
		SELECT 's'||i,?,'submit:steer','completed',5,1,1,zeroblob(32) FROM slots`, branchWindowLimit-1, l.ID)
	require.NoError(t, err)
	ops = check(branchWindowLimit)
	require.That(t, ops[0].ID == "fresh", ops[0])
	add("overflow", "steer", "unknown", 6)
	check(0) // Never return a truncated prefix or promote a suffix.
	add("reset", "next", "accepted", 7)
	ops = check(1)
	require.That(t, ops[0].ID == "reset", ops)
}
