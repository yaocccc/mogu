package catalog

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/require"
)

// A creation begins after page one has been indexed and before the scan
// receives its second page. The stale scan must not steal the new native ID.
func TestMultiBackendDiscoveryRace(t *testing.T) {
	st := testStore(t, filepath.Join(t.TempDir(), "state"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	first, late := native("n", "first", "/one"), native("n", "new", "/two")
	d := &scanDriver{ns: "n", page: func(c context.Context, cursor string) (driver.Page, error) {
		if cursor == "" {
			return driver.Page{Entries: []driver.Metadata{first}, Next: "p2"}, nil
		}
		close(entered)
		select {
		case <-release:
			return driver.Page{Entries: []driver.Metadata{late}}, nil
		case <-c.Done():
			return driver.Page{}, c.Err()
		}
	}, probe: func(context.Context, driver.NativeKey) error { return nil }}
	reg := scanRegistry(t, d)
	sc := NewScanner(reg, st, nil)
	done := make(chan error, 1)
	go func() { done <- sc.scan(ctx, reg.Instances()[0], nil, func() {}) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("no first page")
	}
	created, err := st.BeginCreate(ctx, Intent{OperationID: "op", Instance: "0", Kind: "test", Namespace: "n", CWD: "/two"})
	require.NoError(t, err)
	close(release)
	select {
	case err = <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("scan remained blocked")
	}
	rows := listing(t, st, "", false)
	require.That(t, len(rows) == 1 && rows[0].CWD == "/one", "unbound create escaped")
	bound, err := st.CommitCreate(ctx, "op", "0", late)
	require.That(t, err == nil && bound.ID == created.ID, bound, err)
	rows = listing(t, st, "", false)
	require.That(t, len(rows) == 2, "duplicate or lost row", len(rows))
}

// Scan actual SQLite metadata (not strings sorted in a benchmark). The
// native sources overlap text IDs/CWDs, but not storage identities.
func BenchmarkMultiBackendCatalog3000(b *testing.B) {
	st, err := Open(filepath.Join(b.TempDir(), "state"), testFormat.IndexFormat)
	require.NoError(b, err)
	defer st.Close()
	var ds []*drivertest.Fake
	var instances []driver.Instance
	for _, kind := range []string{"pi", "codex"} {
		f := drivertest.New(drivertest.Config{Kind: kind, Namespace: kind, PageSize: 100})
		for i := range 1500 {
			f.Seed(fmt.Sprintf("id-%04d", i), fmt.Sprintf("/project/%02d", i%30), "", nil)
		}
		ds = append(ds, f)
		instances = append(instances, driver.Instance{ID: kind, Kind: kind, Driver: f, Health: driver.Ready})
	}
	reg, err := driver.NewRegistry(instances...)
	require.NoError(b, err)
	s := NewScanner(reg, st, nil)
	s.Start(b.Context())
	defer s.Close()
	wait := func(b *testing.B, pages [2]int) {
		b.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			a, c := ds[0].Counts(), ds[1].Counts()
			status := s.Status()
			require.That(b, a.DiscoveryPages <= pages[0] && c.DiscoveryPages <= pages[1], "redundant discovery", pages, a, c)
			if a.DiscoveryPages == pages[0] && c.DiscoveryPages == pages[1] && status[0].Complete && status[1].Complete {
				return
			}
			require.That(b, !(time.Now().After(deadline)), status, pages, a, c)
			time.Sleep(time.Millisecond)
		}
	}
	wait(b, [2]int{15, 15})
	dirs, err := st.Dirs(b.Context())
	require.That(b, err == nil && len(dirs) == 30, len(dirs), err)
	b.Run("stable-list", func(b *testing.B) {
		beforeA, beforeB := ds[0].Counts(), ds[1].Counts()
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			seen := make(map[string]bool, 3000)
			cursor := ""
			for range 15 {
				page, err := st.ListPage(b.Context(), "", false, 200, cursor)
				require.That(b, err == nil && len(page.Rows) == 200, len(page.Rows), err)
				for _, r := range page.Rows {
					seen[r.ID] = true
				}
				cursor = page.Next
			}
			require.That(b, len(seen) == 3000 && cursor == "", "aliased IDs", len(seen), cursor)
		}
		b.StopTimer()
		require.That(b, ds[0].Counts() == beforeA && ds[1].Counts() == beforeB, "stable listing touched native sources")
	})
	// Each refresh must scan both sources exactly once, regardless of readers.
	ds[0].Seed("new-1501", "/project/00", "", nil)
	b.Run("shared-refresh", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			a, c := ds[0].Counts(), ds[1].Counts()
			s.Refresh()
			wait(b, [2]int{a.DiscoveryPages + 16, c.DiscoveryPages + 15})
		}
		b.StopTimer()
		page, err := st.ListPage(b.Context(), "/project/00", false, 200, "")
		require.That(b, err == nil && len(page.Rows) == 101, len(page.Rows), err)
	})
	for _, d := range ds {
		if c := d.Counts(); c.Opened != 0 || c.HistoryReads != 0 {
			b.Fatal(c)
		}
	}
}

// A root-scoped refresh must only materialize its own namespace. The rows
// are archived to exclude backend I/O from this membership benchmark.
func BenchmarkRootMembership(b *testing.B) {
	const rows = 12000
	for _, roots := range []int{1, 12, 120} {
		b.Run(fmt.Sprintf("roots=%d", roots), func(b *testing.B) {
			ctx := b.Context()
			s, err := Open("", testFormat.IndexFormat)
			require.NoError(b, err)
			defer s.Close()
			_, err = s.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM n WHERE i+1<?)
				INSERT INTO logical_sessions(logical_id,raw_cwd,cwd,created,activity,state,hidden)
				SELECT printf('%08d',i),'/project','/project',i,0,'visible',1 FROM n`, rows)
			require.NoError(b, err)
			_, err = s.db.Exec(`INSERT INTO native_sessions(native_key,logical_id,driver,namespace,native_id,discriminator,instance)
				SELECT logical_id,logical_id,'test',CASE WHEN created%?=0 THEN 'ns' ELSE 'root'||(created%?) END,
				logical_id,'','instance'||(created%?) FROM logical_sessions`, roots, roots, roots)
			require.NoError(b, err)
			_, err = s.db.Exec(`INSERT INTO member_instances SELECT native_key,instance FROM native_sessions`)
			require.NoError(b, err)
			d := &rootedTestDriver{scanDriver: &scanDriver{}, fingerprint: "root"}
			inst := driver.Instance{ID: "instance0", Kind: "test", Driver: d}
			reg, err := driver.NewRegistry(inst)
			require.NoError(b, err)
			sc := NewScanner(reg, s, nil)
			walk := func(_ context.Context, _ func(driver.Metadata, int64, *driver.NativeKey) error) error {
				n := len(s.scans[scanScope{inst.ID, "ns"}].rows)
				require.Thatf(b, n == rows/roots, "%d records", n)
				return nil
			}
			b.ReportAllocs()
			for b.Loop() {
				require.NoError(b, sc.scan(ctx, inst, walk, func() { b.Fatal("unexpected write") }))
			}
		})
	}
}

// Exercise the worst case for a reservation: all members in one namespace,
// and no matching locator to short-circuit the transaction.
func BenchmarkLocatorConflict12000(b *testing.B) {
	ctx := b.Context()
	s, err := Open("", testFormat.IndexFormat)
	require.NoError(b, err)
	defer s.Close()
	_, err = s.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM n WHERE i<11999)
		INSERT INTO logical_sessions(logical_id,raw_cwd,cwd,created,activity,state,hidden)
		SELECT printf('%08d',i),'/project','/project',i,0,'visible',1 FROM n`)
	require.NoError(b, err)
	_, err = s.db.ExecContext(ctx, `INSERT INTO native_sessions(native_key,logical_id,driver,namespace,native_id,discriminator,instance)
		SELECT json_array('pi','ns',logical_id,'1.2:'||logical_id||'.jsonl'),logical_id,'pi','ns',logical_id,
		'1.2:'||logical_id||'.jsonl','instance' FROM logical_sessions`)
	require.NoError(b, err)
	b.ReportAllocs()
	for b.Loop() {
		require.NoError(b, s.write(ctx, func(tx *writeTx) error {
			return tx.checkReservations(Intent{Kind: "pi", Namespace: "ns", ReservedPath: "new.jsonl"}, "/project", "new.jsonl")
		}))
	}
}

func BenchmarkScannerColdImport(b *testing.B) {
	const total = 300
	entries := make([]driver.Metadata, total)
	for i := range total {
		entries[i] = native("ns", fmt.Sprintf("id-%04d", i), fmt.Sprintf("/project/%02d", i%10))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		b.StopTimer()
		st, err := Open(filepath.Join(b.TempDir(), "state"), testFormat.IndexFormat)
		require.NoError(b, err)
		d := &scanDriver{ns: "ns"}
		inst := driver.Instance{ID: "pi", Kind: "test", Driver: d}
		reg, err := driver.NewRegistry(inst)
		require.NoError(b, err)
		sc := NewScanner(reg, st, nil)
		walk := func(_ context.Context, visit func(driver.Metadata, int64, *driver.NativeKey) error) error {
			for i, m := range entries {
				var parent *driver.NativeKey
				if i > 0 && i%5 == 0 {
					parent = &entries[i-1].Key
				}
				if err := visit(m, int64(1000+i), parent); err != nil {
					return err
				}
			}
			return nil
		}
		b.StartTimer()
		require.NoError(b, sc.scan(b.Context(), inst, walk, func() {}))
		b.StopTimer()
		require.NoError(b, st.Close())
	}
}
