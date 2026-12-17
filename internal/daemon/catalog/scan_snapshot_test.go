package catalog

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestStableScanIsReadOnly(t *testing.T) {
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
		if p := s.scans[scanScope{i.ID, "ns"}]; p.rows != nil {
			t.Fatal("retained snapshot after scan")
		}
		return changed
	}
	require.That(t, scan(a), "new sessions not published")
	scan(b)
	c, err := s.Resolve(ctx, child.Key)
	require.NoError(t, err)
	p, err := s.Resolve(ctx, parent.Key)
	require.That(t, err == nil && c.ParentID == p.ID && c.Activity == at, c, p, err)
	aliases, err := s.Aliases(ctx, child.Key)
	require.That(t, err == nil && len(aliases) == 2 && aliases[1] == "b", aliases, err)
	before, err := s.SegmentScans(ctx, c.ID)
	require.NoError(t, err)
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
	after, err := s.SegmentScans(ctx, c.ID)
	require.That(t, err == nil && len(after) == 2 && len(before) == 2 && after[0].Generation == before[0].Generation+2 && after[1].Generation == before[1].Generation+2, before, after, err)

	at++
	child.CWD = "/other"
	require.That(t, scan(a), "missed activity or cwd change")
	latest, err := s.Resolve(ctx, child.Key)
	require.That(t, err == nil && latest.Activity == at && latest.ID == c.ID, latest, err)
	members, err := s.Members(ctx, c.ID)
	require.That(t, err == nil && members[0].Availability == "cwd_changed" && members[0].Instance == "a", members, err)
	child.CWD = c.CWD
	require.That(t, scan(a) && !scan(a), "recovery did not settle")
}

func TestScanSnapshotExcludesNewSessionsAndRechecksProbe(t *testing.T) {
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
	ms, err := s.Members(ctx, l.ID)
	require.That(t, err == nil && ms[0].Availability == "missing", ms, err)
	d.page = func(context.Context, string) (driver.Page, error) {
		return driver.Page{Entries: []driver.Metadata{old, newSession}}, nil
	}
	require.NoError(t, sc.scan(ctx, i, nil, func() {}))
	ms, err = s.Members(ctx, l.ID)
	require.That(t, err == nil && ms[0].Availability == "available" && len(listing(t, s, "", false)) == 2, ms, err)
}

func TestScanUpgradeV8KeepsRootAndOwner(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	s := testStore(t, dir)
	m := native("ns", "id", "/project")
	owner := observe(t, s, "a", m)
	_, err := s.db.Exec(restoreV8 + `
		UPDATE native_sessions SET discovery_batch=12;
		INSERT INTO discovery_state VALUES('a','ns',12,0,'storage_changed','pin'),('other','ns',5,1,'available','');
		PRAGMA user_version=8`)
	require.NoError(t, err)
	require.NoError(t, checkSchema(ctx, s.db, 8))
	require.NoError(t, s.Close())

	for range 2 {
		s = testStore(t, dir)
		require.NoError(t, checkSchema(ctx, s.db, 9))
		got, err := s.Resolve(ctx, m.Key)
		require.That(t, err == nil && got == owner, got, err)
		var count int
		require.NoError(t, s.db.QueryRow(`SELECT count(*) FROM discovery_roots`).Scan(&count))
		require.That(t, count == 1, count)
		var pin string
		var changed bool
		require.NoError(t, s.db.QueryRow(`SELECT root_id,storage_changed FROM discovery_roots WHERE instance='a' AND namespace='ns'`).Scan(&pin, &changed))
		require.That(t, changed && pin == "pin", pin, changed)
		_, err = s.beginRootScan(ctx, driver.Instance{ID: "a", Kind: "test"}, "ns", "replacement")
		require.That(t, errors.Is(err, driver.ErrHistory), err)
		require.NoError(t, s.Close())
	}
	files, err := filepath.Glob(filepath.Join(dir, "sessions", "backup-v8-*.sqlite"))
	require.That(t, err == nil && len(files) == 1, files, err)
	b, err := sql.Open("sqlite", "file:"+files[0]+"?mode=ro")
	require.NoError(t, err)
	defer b.Close()
	require.NoError(t, checkSchema(ctx, b, 8))
	var batch int
	require.NoError(t, b.QueryRow(`SELECT discovery_batch FROM native_sessions WHERE logical_id=?`, owner.ID).Scan(&batch))
	require.That(t, batch == 12, batch)
}
