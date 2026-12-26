package catalog

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendPiPathFenceRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state")
	s, e := Open(path, testFormat.IndexFormat)
	require.NoError(t, e)
	i := Intent{OperationID: "interrupted", Instance: "pi", Kind: "pi", Namespace: "/ns", CWD: "/work", ReservedPath: "sub/draft.jsonl"}
	d, e := s.BeginCreate(ctx, i)
	require.NoError(t, e)
	require.NoError(t, s.RecordCreateLease(ctx, i.OperationID, i.ReservedPath, "1.a"))
	require.NoError(t, s.Close())
	s = testStore(t, path)
	p, e := s.PendingCreates(ctx)
	require.That(t, e == nil && len(p) == 1 && p[0].ReservedPath == i.ReservedPath && p[0].Reserved == nil, p, e)
	require.NoError(t, s.MarkCreateUnknown(ctx, i.OperationID))
	again, e := s.BeginCreate(ctx, i)
	require.That(t, e == nil && !again.Dispatch && again.ID == d.ID && again.Stage == "create_unknown", again, e)
	for _, tc := range []struct {
		disc, ns string
		blocked  bool
	}{{"1.a:sub/renamed.jsonl", "/ns", true}, {"2.b:sub/draft.jsonl", "/ns", true}, {"3.c:sub/other.jsonl", "/ns", false}, {"1.a:sub/draft.jsonl", "/other-ns", false}} {
		m := driver.Metadata{Key: driver.NativeKey{Kind: "pi", Namespace: tc.ns, ID: "same", Discriminator: tc.disc}, CWD: "/work"}
		v := observe(t, s, "pi", m)
		require.That(t, (v.ID == "") == tc.blocked, tc, v)
	}
}

func TestMultiBackendPiPathFence(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t, filepath.Join(t.TempDir(), "state"))
	i := Intent{OperationID: "new", Instance: "pi1", Kind: "pi", Namespace: "/store", CWD: "/work", ReservedPath: "sub/a:b.jsonl"}
	d, e := s.BeginCreate(ctx, i)
	require.That(t, e == nil && d.Dispatch, d, e)
	key := driver.NativeKey{Kind: "pi", Namespace: i.Namespace, ID: "live", Discriminator: "1.2:" + i.ReservedPath}
	m := driver.Metadata{Key: key, CWD: i.CWD}
	_, e = s.CommitCreate(ctx, i.OperationID, i.Instance, m)
	require.That(t, errors.Is(e, ErrConflict), "path without lease committed", e)
	e = s.RecordCreateLease(ctx, i.OperationID, i.ReservedPath, "1.2")
	require.NoError(t, e)
	for _, rel := range []string{"../evil.jsonl", "/evil.jsonl", "sub/../x.jsonl"} {
		bad := i
		bad.ReservedPath = rel
		_, e := s.BeginCreate(ctx, bad)
		require.That(t, errors.Is(e, ErrConflict), rel, e)
	}
	exact := i
	exact.OperationID = "overlap"
	exact.ReservedPath = ""
	exact.Reserved = &key
	_, e = s.BeginCreate(ctx, exact)
	require.That(t, errors.Is(e, ErrPending), e)
	l := observe(t, s, "otherInstance", m)
	require.That(t, l.ID == "", l)
	replacement := m
	replacement.Key.Discriminator = "1.3:" + i.ReservedPath
	l = observe(t, s, "otherInstance", replacement)
	require.That(t, l.ID == "", l)
	_, e = s.CommitCreate(ctx, i.OperationID, i.Instance, replacement)
	require.That(t, errors.Is(e, ErrConflict), "replacement at reserved name committed", e)
	var n int
	e = s.db.QueryRow(`SELECT count(*) FROM operations o, json_each(o.uncertain_keys)`).Scan(&n)
	require.That(t, e == nil && n == 2, n, e)
	_, e = s.BeginCreate(ctx, exact)
	require.That(t, errors.Is(e, ErrPending), e)
	moved := m
	moved.Key.Discriminator = "1.2:sub/moved.jsonl"
	l = observe(t, s, "pi1", moved)
	require.That(t, l.ID == "", "renamed inode published", l)
	_, e = s.CommitCreate(ctx, i.OperationID, i.Instance, moved)
	require.That(t, errors.Is(e, ErrConflict), e)
	other := i
	other.OperationID = "another"
	other.ReservedPath = "sub/other.jsonl"
	_, e = s.BeginCreate(ctx, other)
	require.NoError(t, e)
	pending, e := s.PendingCreates(ctx)
	require.That(t, e == nil && len(pending) == 2 && pending[1].Reserved == nil && pending[1].ReservedPath == i.ReservedPath, pending, e)
	_, e = s.CommitCreate(ctx, i.OperationID, i.Instance, m)
	require.That(t, errors.Is(e, ErrConflict), "accepted after conflicting candidate", e)
	l = observe(t, s, "pi1", m)
	require.That(t, l.ID == "", l)
	require.NoError(t, s.DiscardEmptyCreate(ctx, other.OperationID))
	a, e := s.BeginCreate(ctx, other)
	require.That(t, e == nil && !a.Dispatch && a.Stage == "discarded_empty", a, e)
}
