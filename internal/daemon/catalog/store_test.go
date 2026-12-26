package catalog

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func testStore(t *testing.T, path string) *Store {
	t.Helper()
	s, e := Open(path, testFormat.IndexFormat)
	require.NoError(t, e)
	t.Cleanup(func() {
		if e := s.Close(); e != nil {
			t.Error(e)
		}
	})
	return s
}
func native(ns, id, cwd string) driver.Metadata {
	return driver.Metadata{Key: driver.NativeKey{Kind: "test", Namespace: ns, ID: id}, CWD: cwd}
}
func observe(t *testing.T, s *Store, instance string, m driver.Metadata) Logical {
	t.Helper()
	l, _, e := s.Observe(t.Context(), instance, m)
	require.NoError(t, e)
	return l
}
func listing(t *testing.T, s *Store, cwd string, hidden bool) []Logical {
	t.Helper()
	p, e := s.ListPage(t.Context(), cwd, hidden, 200, "")
	require.NoError(t, e)
	return p.Rows
}
func TestMultiBackendStoreOwnership(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state")
	s := testStore(t, path)
	a := native("one", "1", "/work/./repo")
	b := native("two", "1", "/work/repo")
	c := native("one", "3", "/work/repo")
	d := native("three", "1", "/tree/repo")
	e := native("one", "5", "relative/path")
	members := []driver.Metadata{a, b, c, d, e}
	l := observe(t, s, "inst", a)
	require.That(t, l.CWD == "/work/repo" && l.RawCWD == a.CWD, l)
	for _, m := range members {
		observe(t, s, "inst", m)
	}
	before := listing(t, s, "", false)
	require.That(t, len(before) == 5 && len(listing(t, s, "/work/repo", false)) == 3, before)
	dirs, err := s.Dirs(ctx)
	require.That(t, err == nil && reflect.DeepEqual(dirs, []string{"", "/tree/repo", "/work/repo"}), dirs, err)
	current, err := s.NativeRef(ctx, l.ID)
	require.That(t, err == nil && current.Key == a.Key, current, err)
	_, err = s.BeginCreate(ctx, Intent{OperationID: "duplicate", Instance: "alias", Kind: c.Key.Kind, Namespace: c.Key.Namespace, CWD: c.CWD, Reserved: &c.Key})
	require.That(t, errors.Is(err, ErrOwnership), err)
	require.NoError(t, s.Rename(ctx, l.ID, "edited"))
	require.NoError(t, s.Hide(ctx, l.ID, true))
	require.NoError(t, s.Close())
	s = testStore(t, path)
	for i := len(members) - 1; i >= 0; i-- {
		_, changed, err := s.Observe(ctx, "alias", members[i])
		require.That(t, err == nil && !changed, changed, err)
	}
	owned, err := s.NativeRef(ctx, l.ID)
	require.That(t, err == nil && owned.Instance == "inst", "an alias took ownership", owned, err)
	hidden := listing(t, s, "", true)
	require.That(t, len(hidden) == 1 && hidden[0].ID == l.ID && hidden[0].Name == "edited" && len(listing(t, s, "", false)) == 4, hidden)
	require.NoError(t, s.Hide(ctx, l.ID, false))
	after := listing(t, s, "", false)
	cursor := ""
	for i, x := range before {
		require.That(t, x.ID == after[i].ID, "list order changed")
		page, err := s.ListPage(ctx, "", false, 1, cursor)
		require.That(t, err == nil && len(page.Rows) == 1 && page.Rows[0].ID == x.ID, page, err)
		cursor = page.Next
	}
	// Independent of Go, a native session cannot get a second owner.
	_, err = s.db.Exec(`INSERT INTO sessions(logical_id,raw_cwd,cwd,state,created,activity,native_key,driver,namespace,native_id,discriminator,instance,availability)
		VALUES('second','/work/repo','/work/repo','visible',0,0,?,?,?,?,?,'inst','available')`, keyID(a.Key), a.Key.Kind, a.Key.Namespace, a.Key.ID, a.Key.Discriminator)
	require.That(t, err != nil, "second owner accepted")
}
func TestMultiBackendStoreConcurrent(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "state")
	ss := []*Store{testStore(t, path), testStore(t, path)}
	var wg sync.WaitGroup
	var start = make(chan struct{})
	for i := range 24 {
		wg.Go(func() {
			<-start
			for j := range 3 {
				m := native("n", fmt.Sprint(j), "/proj")
				if _, _, err := ss[i%2].Observe(t.Context(), "inst", m); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	close(start)
	wg.Wait()
	l := listing(t, ss[0], "", false)
	require.That(t, len(l) == 3, l)
}
func TestMultiBackendStoreCreateFence(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state")
	s := testStore(t, path)
	m := native("n", "assigned-id", "/cwd")
	i := Intent{OperationID: "op", Instance: "a", Kind: "test", Namespace: "n", CWD: "/cwd"}
	l, err := s.BeginCreate(ctx, i)
	require.NoError(t, err)
	r, err := s.BeginCreate(ctx, i)
	require.That(t, err == nil && r.ID == l.ID && l.Dispatch && !r.Dispatch, r, err)
	bad := i
	bad.CWD = "/bad"
	_, err = s.BeginCreate(ctx, bad)
	require.That(t, errors.Is(err, ErrConflict), err)
	got := observe(t, s, "alias", m)
	require.That(t, got.ID == "" && len(listing(t, s, "", false)) == 0, "provisional record leaked")
	competing := i
	competing.OperationID = "competing"
	_, err = s.BeginCreate(ctx, competing)
	require.That(t, errors.Is(err, ErrPending), err)
	require.NoError(t, s.Close())
	s = testStore(t, path)
	pending, err := s.PendingCreates(ctx)
	require.That(t, err == nil && len(pending) == 1 && pending[0].LogicalID == l.ID, pending, err)
	got = observe(t, s, "alias", m)
	require.That(t, got.ID == "", "restart lost fence")
	got = observe(t, s, "a", native("n", "external", "/another/cwd"))
	require.That(t, got.ID == "", "active namespace fence lost")
	require.NoError(t, s.MarkCreateUnknown(ctx, "op"))
	drift := m
	drift.CWD = "/changed"
	got = observe(t, s, "a", drift)
	require.That(t, got.ID == "", "quarantine lost on cwd change")
	got = observe(t, s, "a", native("n", "external", "/another/cwd"))
	require.That(t, got.ID != "", "unrelated directory blocked")
	_, err = s.CommitCreate(ctx, "op", "changed-instance", m)
	require.That(t, errors.Is(err, ErrConflict), err)
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			if i%3 == 0 {
				r, err := s.CommitCreate(ctx, "op", "a", m)
				if err != nil || r.ID != l.ID {
					t.Error(r, err)
				}
			} else {
				r, _, err := s.Observe(ctx, "alias", m)
				if err != nil || (r.ID != "" && r.ID != l.ID) {
					t.Error(r, err)
				}
			}
		})
	}
	wg.Wait()
	found := listing(t, s, "/cwd", false)
	require.That(t, len(found) == 1 && found[0].ID == l.ID, found)
	p, err := s.PendingCreates(ctx)
	require.That(t, err == nil && len(p) == 0, p, err)
	wrong := m
	wrong.Key.ID = "different"
	_, err = s.CommitCreate(ctx, "op", "a", wrong)
	require.That(t, errors.Is(err, ErrConflict), err)
	got = observe(t, s, "alias", m)
	require.That(t, got.ID == l.ID, got)
	i.OperationID = "reserved"
	i.Reserved = &wrong.Key
	i.LogicalID = l.ID
	_, err = s.BeginCreate(ctx, i)
	require.That(t, err != nil, "creation may not attach to an existing session")
	i.LogicalID = ""
	_, err = s.BeginCreate(ctx, i)
	require.NoError(t, err)
	got = observe(t, s, "alias", wrong)
	require.That(t, got.ID == "", got)
	_, err = s.CommitCreate(ctx, i.OperationID, "a", m)
	require.That(t, errors.Is(err, ErrConflict), err)
	require.NoError(t, s.EndUnsentCreate(ctx, i.OperationID))
	_, err = s.BeginCreate(ctx, i)
	require.That(t, errors.Is(err, ErrConflict), err)
}
func TestMultiBackendStoreScanEvidence(t *testing.T) {
	t.Parallel()
	s := testStore(t, "")
	ctx := t.Context()
	m := native("n", "id", "/cwd")
	l := observe(t, s, "a", m)
	x, e := s.BeginScan(ctx, "a", "n")
	require.NoError(t, e)
	require.NoError(t, s.FinishScan(ctx, x, false))
	_, e = s.NoteMissing(ctx, x, m.Key, driver.ErrNotFound)
	require.That(t, errors.Is(e, ErrStaleScan), e)
	y, e := s.BeginScan(ctx, "a", "n")
	require.NoError(t, e)
	_, _, e = s.ObserveScan(ctx, x, m)
	require.That(t, errors.Is(e, ErrStaleScan), e)
	require.NoError(t, s.FinishScan(ctx, y, true))
	_, e = s.NoteMissing(ctx, y, m.Key, context.DeadlineExceeded)
	require.That(t, e != nil, "timeout accepted as missing")
	ch, e := s.NoteMissing(ctx, y, m.Key, driver.ErrNotFound)
	require.That(t, e == nil && ch, ch, e)
	cur, e := s.NativeRef(ctx, l.ID)
	require.That(t, e == nil && cur.Availability == "missing", cur, e)
	_, ch, e = s.Observe(ctx, "a", m)
	require.That(t, ch && e == nil, ch, e)
	ch, e = s.NoteMissing(ctx, y, m.Key, driver.ErrNotFound)
	require.That(t, !ch && e == nil, "positive observation overtaken", ch, e)
}
func TestMultiBackendStorePrivateDigest(t *testing.T) {
	t.Parallel()
	a, b := testStore(t, ""), testStore(t, "")
	in := []byte("a short test prompt used only in memory")
	require.That(t, !bytes.Equal(a.Digest(in), b.Digest(in)), "digest not installation-specific")
	p := a.temp
	raw, e := os.ReadFile(filepath.Join(p, "sessions", "index.sqlite"))
	require.That(t, e == nil && !bytes.Contains(raw, in), "input persisted", e)
	require.NoError(t, a.Close())
	_, e = os.Stat(p)
	require.That(t, os.IsNotExist(e), "temporary index not removed", e)
	_, e = b.Get(t.Context(), "missing")
	require.That(t, errors.Is(e, sql.ErrNoRows), e)
}
