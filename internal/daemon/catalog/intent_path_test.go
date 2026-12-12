package catalog

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendPiPathFenceRecovery(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state")
	s, e := Open(path)
	require.NoError(t, e)
	i := Intent{OperationID: "interrupted", Instance: "pi", Kind: "pi", Namespace: "/ns", CWD: "/work", ReservedPath: "sub/draft.jsonl"}
	d, e := s.BeginCreate(ctx, i)
	require.NoError(t, e)
	if e = s.RecordCreateLease(ctx, i.OperationID, i.ReservedPath, "1.a"); e != nil {
		t.Fatal(e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s = testStore(t, path)
	p, e := s.PendingCreates(ctx)
	require.That(t, e == nil && len(p) == 1 && p[0].ReservedPath == i.ReservedPath && p[0].Reserved == nil, p, e)
	if e = s.MarkCreateUnknown(ctx, i.OperationID); e != nil {
		t.Fatal(e)
	}
	if again, e := s.BeginCreate(ctx, i); e != nil || again.Dispatch || again.ID != d.ID || again.Stage != "create_unknown" {
		t.Fatal(again, e)
	}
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
	ctx := t.Context()
	s := testStore(t, filepath.Join(t.TempDir(), "state"))
	i := Intent{OperationID: "new", Instance: "pi1", Kind: "pi", Namespace: "/store", CWD: "/work", ReservedPath: "sub/a:b.jsonl"}
	d, e := s.BeginCreate(ctx, i)
	require.That(t, e == nil && d.Dispatch, d, e)
	key := driver.NativeKey{Kind: "pi", Namespace: i.Namespace, ID: "live", Discriminator: "1.2:" + i.ReservedPath}
	m := driver.Metadata{Key: key, CWD: i.CWD}
	if _, e = s.CommitCreate(ctx, i.OperationID, i.Instance, m); !errors.Is(e, ErrConflict) {
		t.Fatal("path without lease committed", e)
	}
	if e = s.RecordCreateLease(ctx, i.OperationID, i.ReservedPath, "1.2"); e != nil {
		t.Fatal(e)
	}
	for _, rel := range []string{"../evil.jsonl", "/evil.jsonl", "sub/../x.jsonl"} {
		bad := i
		bad.ReservedPath = rel
		if _, e := s.BeginCreate(ctx, bad); !errors.Is(e, ErrConflict) {
			t.Fatal(rel, e)
		}
	}
	exact := i
	exact.OperationID = "overlap"
	exact.ReservedPath = ""
	exact.Reserved = &key
	if _, e := s.BeginCreate(ctx, exact); !errors.Is(e, ErrPending) {
		t.Fatal(e)
	}
	if l := observe(t, s, "otherInstance", m); l.ID != "" {
		t.Fatal(l)
	}
	replacement := m
	replacement.Key.Discriminator = "1.3:" + i.ReservedPath
	if l := observe(t, s, "otherInstance", replacement); l.ID != "" {
		t.Fatal(l)
	}
	if _, e = s.CommitCreate(ctx, i.OperationID, i.Instance, replacement); !errors.Is(e, ErrConflict) {
		t.Fatal("replacement at reserved name committed", e)
	}
	var n int
	if e = s.db.QueryRow(`SELECT count(*) FROM uncertain_candidates`).Scan(&n); e != nil || n != 2 {
		t.Fatal(n, e)
	}
	if e = s.Claim(ctx, d.ID, "pi1", m); !errors.Is(e, ErrPending) {
		t.Fatal(e)
	}
	moved := m
	moved.Key.Discriminator = "1.2:sub/moved.jsonl"
	if l := observe(t, s, "pi1", moved); l.ID != "" {
		t.Fatal("renamed inode published", l)
	}
	if _, e = s.CommitCreate(ctx, i.OperationID, i.Instance, moved); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	other := i
	other.OperationID = "another"
	other.ReservedPath = "sub/other.jsonl"
	if _, e = s.BeginCreate(ctx, other); e != nil {
		t.Fatal(e)
	}
	pending, e := s.PendingCreates(ctx)
	require.That(t, e == nil && len(pending) == 2 && pending[1].Reserved == nil && pending[1].ReservedPath == i.ReservedPath, pending, e)
	if _, e = s.CommitCreate(ctx, i.OperationID, i.Instance, m); !errors.Is(e, ErrConflict) {
		t.Fatal("accepted after conflicting candidate", e)
	}
	if l := observe(t, s, "pi1", m); l.ID != "" {
		t.Fatal(l)
	}
	if e = s.DiscardEmptyCreate(ctx, other.OperationID); e != nil {
		t.Fatal(e)
	}
	if a, e := s.BeginCreate(ctx, other); e != nil || a.Dispatch || a.Stage != "discarded_empty" {
		t.Fatal(a, e)
	}
}
