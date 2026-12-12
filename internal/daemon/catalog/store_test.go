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
)

func testStore(t *testing.T, path string) *Store {
	t.Helper()
	s, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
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
	if e != nil {
		t.Fatal(e)
	}
	return l
}
func listing(t *testing.T, s *Store, cwd string, hidden bool) []Logical {
	t.Helper()
	l, e := s.List(t.Context(), cwd, hidden, 0, 0)
	if e != nil {
		t.Fatal(e)
	}
	return l
}
func TestMultiBackendStoreOwnership(t *testing.T) {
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
	if l.CWD != "/work/repo" || l.RawCWD != a.CWD || l.HistorySeq != 0 {
		t.Fatal(l)
	}
	for _, m := range []driver.Metadata{b, c} {
		if err := s.Claim(ctx, l.ID, "inst", m); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range members {
		observe(t, s, "inst", m)
	}
	before := listing(t, s, "", false)
	if len(before) != 3 || len(listing(t, s, "/work/repo", false)) != 1 {
		t.Fatal(before)
	}
	dirs, err := s.Dirs(ctx)
	if err != nil || !reflect.DeepEqual(dirs, []string{"", "/tree/repo", "/work/repo"}) {
		t.Fatal(dirs, err)
	}
	found, err := s.Members(ctx, l.ID)
	if err != nil || len(found) != 3 {
		t.Fatal(found, err)
	}
	other := observe(t, s, "inst", d)
	if err := s.Claim(ctx, other.ID, "alias", c); !errors.Is(err, ErrOwnership) {
		t.Fatal(err)
	}
	if err := s.Rename(ctx, l.ID, "edited"); err != nil {
		t.Fatal(err)
	}
	if err := s.Hide(ctx, l.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, path)
	for i := len(members) - 1; i >= 0; i-- {
		_, changed, err := s.Observe(ctx, "alias", members[i])
		if err != nil || changed {
			t.Fatal(changed, err)
		}
	}
	aliases, err := s.Aliases(ctx, a.Key)
	if err != nil || !reflect.DeepEqual(aliases, []string{"alias", "inst"}) {
		t.Fatal(aliases, err)
	}
	hidden := listing(t, s, "", true)
	if len(hidden) != 1 || hidden[0].ID != l.ID || hidden[0].Name != "edited" || len(listing(t, s, "", false)) != 2 {
		t.Fatal(hidden)
	}
	if err := s.Hide(ctx, l.ID, false); err != nil {
		t.Fatal(err)
	}
	after := listing(t, s, "", false)
	for i, x := range before {
		if x.ID != after[i].ID {
			t.Fatal("list order changed")
		}
		page, err := s.List(ctx, "", false, i, 1)
		if err != nil || len(page) != 1 || page[0].ID != x.ID {
			t.Fatal(page, err)
		}
	}
	// Database constraints, independent of the Go claim path.
	for _, q := range []struct {
		q    string
		args []any
	}{{`INSERT INTO segments(segment_id,logical_id,ordinal,native_key,state) VALUES('wrong',?,2,?,'sealed')`, []any{other.ID, keyID(a.Key)}}, {`INSERT INTO segments(segment_id,logical_id,ordinal,native_key,state) VALUES('extra',?,2,?,'open')`, []any{l.ID, keyID(b.Key)}}} {
		if _, err := s.db.Exec(q.q, q.args...); err == nil {
			t.Fatal("invalid segment accepted")
		}
	}
}
func TestMultiBackendStoreConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	ss := []*Store{testStore(t, path), testStore(t, path)}
	var wg sync.WaitGroup
	var start = make(chan struct{})
	for i := range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := range 3 {
				m := native("n", fmt.Sprint(j), "/proj")
				if _, _, err := ss[i%2].Observe(t.Context(), "inst", m); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	if l := listing(t, ss[0], "", false); len(l) != 3 {
		t.Fatal(l)
	}
}
func TestMultiBackendStoreCreateFence(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state")
	s := testStore(t, path)
	m := native("n", "assigned-id", "/cwd")
	i := Intent{OperationID: "op", Instance: "a", Kind: "test", Namespace: "n", CWD: "/cwd"}
	l, err := s.BeginCreate(ctx, i)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.BeginCreate(ctx, i)
	if err != nil || r.ID != l.ID || !l.Dispatch || r.Dispatch {
		t.Fatal(r, err)
	}
	bad := i
	bad.CWD = "/bad"
	if _, err := s.BeginCreate(ctx, bad); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if got := observe(t, s, "alias", m); got.ID != "" || len(listing(t, s, "", false)) != 0 {
		t.Fatal("provisional record leaked")
	}
	if err := s.Claim(ctx, l.ID, "a", m); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, path)
	pending, err := s.PendingCreates(ctx)
	if err != nil || len(pending) != 1 || pending[0].LogicalID != l.ID {
		t.Fatal(pending, err)
	}
	if got := observe(t, s, "alias", m); got.ID != "" {
		t.Fatal("restart lost fence")
	}
	if got := observe(t, s, "a", native("n", "external", "/another/cwd")); got.ID != "" {
		t.Fatal("active namespace fence lost")
	}
	if err := s.MarkCreateUnknown(ctx, "op"); err != nil {
		t.Fatal(err)
	}
	drift := m
	drift.CWD = "/changed"
	if got := observe(t, s, "a", drift); got.ID != "" {
		t.Fatal("quarantine lost on cwd change")
	}
	if got := observe(t, s, "a", native("n", "external", "/another/cwd")); got.ID == "" {
		t.Fatal("unrelated directory blocked")
	}
	if _, err := s.CommitCreate(ctx, "op", "changed-instance", m); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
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
		}()
	}
	wg.Wait()
	found := listing(t, s, "/cwd", false)
	if len(found) != 1 || found[0].ID != l.ID {
		t.Fatal(found)
	}
	p, err := s.PendingCreates(ctx)
	if err != nil || len(p) != 0 {
		t.Fatal(p, err)
	}
	wrong := m
	wrong.Key.ID = "different"
	if _, err := s.CommitCreate(ctx, "op", "a", wrong); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if got := observe(t, s, "alias", m); got.ID != l.ID {
		t.Fatal(got)
	}
	i.OperationID = "reserved"
	i.Reserved = &wrong.Key
	i.LogicalID = l.ID
	if _, err := s.BeginCreate(ctx, i); err != nil {
		t.Fatal(err)
	}
	if got := observe(t, s, "alias", wrong); got.ID != "" {
		t.Fatal(got)
	}
	if _, err := s.CommitCreate(ctx, i.OperationID, "a", m); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if err := s.EndUnsentCreate(ctx, i.OperationID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginCreate(ctx, i); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}
func TestMultiBackendStoreScanEvidence(t *testing.T) {
	s := testStore(t, "")
	ctx := t.Context()
	m := native("n", "id", "/cwd")
	l := observe(t, s, "a", m)
	x, e := s.BeginScan(ctx, "a", "n")
	if e != nil {
		t.Fatal(e)
	}
	if e = s.FinishScan(ctx, x, false); e != nil {
		t.Fatal(e)
	}
	if _, e := s.NoteMissing(ctx, x, m.Key, driver.ErrNotFound); !errors.Is(e, ErrStaleScan) {
		t.Fatal(e)
	}
	y, e := s.BeginScan(ctx, "a", "n")
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e := s.ObserveScan(ctx, x, m); !errors.Is(e, ErrStaleScan) {
		t.Fatal(e)
	}
	if e = s.FinishScan(ctx, y, true); e != nil {
		t.Fatal(e)
	}
	if _, e := s.NoteMissing(ctx, y, m.Key, context.DeadlineExceeded); e == nil {
		t.Fatal("timeout accepted as missing")
	}
	if ch, e := s.NoteMissing(ctx, y, m.Key, driver.ErrNotFound); e != nil || !ch {
		t.Fatal(ch, e)
	}
	ms, e := s.Members(ctx, l.ID)
	if e != nil || len(ms) != 1 || ms[0].Availability != "missing" {
		t.Fatal(ms, e)
	}
	if _, ch, e := s.Observe(ctx, "a", m); !ch || e != nil {
		t.Fatal(ch, e)
	}
	if ch, e := s.NoteMissing(ctx, y, m.Key, driver.ErrNotFound); ch || e != nil {
		t.Fatal("positive observation overtaken", ch, e)
	}
}
func TestMultiBackendStorePrivateDigest(t *testing.T) {
	a, b := testStore(t, ""), testStore(t, "")
	in := []byte("a short test prompt used only in memory")
	if bytes.Equal(a.Digest(in), b.Digest(in)) {
		t.Fatal("digest not installation-specific")
	}
	p := a.temp
	raw, e := os.ReadFile(filepath.Join(p, "sessions", "index.sqlite"))
	if e != nil || bytes.Contains(raw, in) {
		t.Fatal("input persisted", e)
	}
	if e = a.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(p); !os.IsNotExist(e) {
		t.Fatal("temporary index not removed", e)
	}
	if _, e = b.Get(t.Context(), "missing"); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal(e)
	}
}
