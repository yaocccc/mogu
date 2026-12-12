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
	d := &scanDriver{page: func(c context.Context, cursor string) (driver.Page, error) {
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
	if rows := listing(t, st, "", false); len(rows) != 1 || rows[0].CWD != "/one" {
		t.Fatal("unbound create escaped")
	}
	bound, err := st.CommitCreate(ctx, "op", "0", late)
	require.That(t, err == nil && bound.ID == created.ID, bound, err)
	if rows := listing(t, st, "", false); len(rows) != 2 {
		t.Fatal("duplicate or lost row", len(rows))
	}
}

// Scan actual SQLite metadata (not strings sorted in a benchmark). The
// native sources overlap text IDs/CWDs, but not storage identities.
func BenchmarkMultiBackendCatalog3000(b *testing.B) {
	st, err := Open(filepath.Join(b.TempDir(), "state"))
	if err != nil {
		b.Fatal(err)
	}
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
	if err != nil {
		b.Fatal(err)
	}
	s := NewScanner(reg, st, nil)
	s.Start(b.Context())
	defer s.Close()
	wait := func(b *testing.B, pages [2]int) {
		b.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			a, c := ds[0].Counts(), ds[1].Counts()
			status := s.Status()
			if a.DiscoveryPages > pages[0] || c.DiscoveryPages > pages[1] {
				b.Fatal("redundant discovery", pages, a, c)
			}
			if a.DiscoveryPages == pages[0] && c.DiscoveryPages == pages[1] && status[0].Complete && status[1].Complete {
				return
			}
			if time.Now().After(deadline) {
				b.Fatal(status, pages, a, c)
			}
			time.Sleep(time.Millisecond)
		}
	}
	wait(b, [2]int{15, 15})
	dirs, err := st.Dirs(b.Context())
	if err != nil || len(dirs) != 30 {
		b.Fatal(len(dirs), err)
	}
	b.Run("stable-list", func(b *testing.B) {
		beforeA, beforeB := ds[0].Counts(), ds[1].Counts()
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			seen := make(map[string]bool, 3000)
			for offset := 0; offset < 3000; offset += 200 {
				rows, err := st.List(b.Context(), "", false, offset, 200)
				if err != nil || len(rows) != 200 {
					b.Fatal(len(rows), err)
				}
				for _, r := range rows {
					seen[r.ID] = true
				}
			}
			if len(seen) != 3000 {
				b.Fatal("aliased IDs", len(seen))
			}
		}
		b.StopTimer()
		if ds[0].Counts() != beforeA || ds[1].Counts() != beforeB {
			b.Fatal("stable listing touched native sources")
		}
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
		rows, err := st.List(b.Context(), "/project/00", false, 0, 200)
		if err != nil || len(rows) != 101 {
			b.Fatal(len(rows), err)
		}
	})
	for _, d := range ds {
		if c := d.Counts(); c.Opened != 0 || c.HistoryReads != 0 {
			b.Fatal(c)
		}
	}
}
