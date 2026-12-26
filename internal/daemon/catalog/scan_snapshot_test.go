package catalog

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestStableScanIsReadOnly(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t, "")
	d := &rootedTestDriver{scanDriver: &scanDriver{}, fingerprint: "original"}
	a := driver.Instance{ID: "a", Kind: "test", Driver: d}
	b := driver.Instance{ID: "b", Kind: "test", Driver: d}
	reg, err := driver.NewRegistry(a, b)
	require.NoError(t, err)
	sc := NewScanner(reg, s, nil)
	parent, child := native("ns", "parent", "/project"), native("ns", "child", "/project")
	at := int64(123)
	walk := func(_ context.Context, visit func(driver.Metadata, int64, *driver.NativeKey) error) error {
		if err := visit(child, at, &parent.Key); err != nil {
			return err
		}
		return visit(parent, 100, nil)
	}
	scan := func(i driver.Instance) bool {
		t.Helper()
		changed := false
		require.NoError(t, sc.scan(ctx, i, walk, func() { changed = true }))
		p := s.scans[scanScope{i.ID, "ns"}]
		require.That(t, p.rows == nil, "retained snapshot after scan")
		return changed
	}
	require.That(t, scan(a), "new sessions not published")
	scan(b)
	c, err := s.Resolve(ctx, child.Key)
	require.NoError(t, err)
	p, err := s.Resolve(ctx, parent.Key)
	require.That(t, err == nil && c.ParentID == p.ID && c.Activity == at, c, p, err)
	owned, err := s.NativeRef(ctx, c.ID)
	require.That(t, err == nil && owned.Instance == "a", "another instance on the same store took ownership", owned, err)
	generation := func(id string) int64 { return s.scans[scanScope{id, "ns"}].published }
	beforeA, beforeB := generation("a"), generation("b")
	changes := func() (n int64) {
		require.NoError(t, s.db.QueryRow("SELECT total_changes()").Scan(&n))
		return
	}
	initial := changes()
	// A no-op UPDATE could escape total_changes(). Disallow even attempted
	// writes while both instances repeat their walks.
	_, err = s.db.Exec("PRAGMA query_only=ON")
	require.NoError(t, err)
	for range 2 {
		require.That(t, !scan(a) && !scan(b), "unchanged session notified")
	}
	_, err = s.db.Exec("PRAGMA query_only=OFF")
	require.NoError(t, err)
	require.That(t, changes() == initial, "steady scan wrote to SQLite")
	require.That(t, generation("a") == beforeA+2 && generation("b") == beforeB+2, "scan generations not published")

	at++
	child.CWD = "/other"
	require.That(t, scan(a), "missed activity or cwd change")
	latest, err := s.Resolve(ctx, child.Key)
	require.That(t, err == nil && latest.Activity == at && latest.ID == c.ID, latest, err)
	member, err := s.NativeRef(ctx, c.ID)
	require.That(t, err == nil && member.Availability == "cwd_changed" && member.Instance == "a", member, err)
	child.CWD = c.CWD
	require.That(t, scan(a) && !scan(a), "recovery did not settle")
}

func TestScanSnapshotExcludesNewSessionsAndRechecksProbe(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := testStore(t, "")
	old, newSession := native("ns", "old", "/project"), native("ns", "new", "/project")
	l := observe(t, s, "0", old)
	d := &scanDriver{}
	sc := NewScanner(scanRegistry(t, d), s, nil)
	i := sc.registry.Instances()[0]
	// Interleave writes in both places where a native callback can race a
	// scan. Neither callback may run under a SQLite transaction or scan lock.
	d.page = func(context.Context, string) (driver.Page, error) {
		observe(t, s, i.ID, newSession)
		return driver.Page{}, nil
	}
	probes := 0
	d.probe = func(_ context.Context, k driver.NativeKey) error {
		probes++
		require.That(t, k == old.Key, "probed a new session", k)
		observe(t, s, "alias", old)
		return driver.ErrNotFound
	}
	require.NoError(t, sc.scan(ctx, i, nil, func() { t.Fatal("stale absence published") }))
	require.That(t, probes == 1, probes)
	d.probe = func(_ context.Context, k driver.NativeKey) error {
		require.That(t, k == old.Key, k)
		return driver.ErrNotFound
	}
	d.page = func(context.Context, string) (driver.Page, error) {
		return driver.Page{Entries: []driver.Metadata{newSession}}, nil
	}
	require.NoError(t, sc.scan(ctx, i, nil, func() {}))
	m, err := s.NativeRef(ctx, l.ID)
	require.That(t, err == nil && m.Availability == "missing", m, err)
	d.page = func(context.Context, string) (driver.Page, error) {
		return driver.Page{Entries: []driver.Metadata{old, newSession}}, nil
	}
	require.NoError(t, sc.scan(ctx, i, nil, func() {}))
	m, err = s.NativeRef(ctx, l.ID)
	require.That(t, err == nil && m.Availability == "available" && len(listing(t, s, "", false)) == 2, m, err)
}

func TestScanRestartKeepsRootAndOwner(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	s := testStore(t, dir)
	m := native("ns", "id", "/project")
	owner := observe(t, s, "a", m)
	_, err := s.db.Exec(`INSERT INTO meta VALUES('["root","a","ns"]','pin'),('["root_changed","a","ns"]',1)`)
	require.NoError(t, err)
	require.NoError(t, s.Close())

	for range 2 {
		s = testStore(t, dir)
		require.NoError(t, checkSchema(ctx, s.db))
		got, err := s.Resolve(ctx, m.Key)
		require.That(t, err == nil && got == owner, got, err)
		var count int
		require.NoError(t, s.db.QueryRow(`SELECT count(*) FROM meta WHERE key LIKE '["root%'`).Scan(&count))
		require.That(t, count == 2, count)
		var pin string
		var changed bool
		require.NoError(t, s.db.QueryRow(`SELECT value,EXISTS(SELECT 1 FROM meta WHERE key='["root_changed","a","ns"]') FROM meta WHERE key='["root","a","ns"]'`).Scan(&pin, &changed))
		require.That(t, changed && pin == "pin", pin, changed)
		_, err = s.beginRootScan(ctx, driver.Instance{ID: "a", Kind: "test"}, "ns", "replacement")
		require.That(t, errors.Is(err, driver.ErrHistory), err)
		require.NoError(t, s.Close())
	}
}
