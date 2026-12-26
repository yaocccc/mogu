package catalog

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

// Deliberately implement only discovery. Calling the embedded driver's Models,
// ReadHistory or Open is a test failure (nil receiver), not a silent no-op.
type scanDriver struct {
	driver.Driver
	ns    string
	page  func(context.Context, string) (driver.Page, error)
	probe func(context.Context, driver.NativeKey) error
}

func (d *scanDriver) Namespace() string {
	if d.ns != "" {
		return d.ns
	}
	return "ns"
}
func (d *scanDriver) Discover(c context.Context, t string) (driver.Page, error) { return d.page(c, t) }
func (d *scanDriver) ProbeMetadata(c context.Context, k driver.NativeKey) error { return d.probe(c, k) }
func scanRegistry(t *testing.T, ds ...*scanDriver) *driver.Registry {
	t.Helper()
	var is []driver.Instance
	for i, d := range ds {
		is = append(is, driver.Instance{ID: fmt.Sprint(i), Kind: "test", Driver: d})
	}
	r, e := driver.NewRegistry(is...)
	require.NoError(t, e)
	return r
}

func TestIncompleteWalkKeepsPositiveObservations(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := testStore(t, "")
	sc := NewScanner(scanRegistry(t, &scanDriver{}), st, nil)
	i := sc.registry.Instances()[0]
	first := native("ns", "first", "/project")
	changed := false
	err := sc.scan(ctx, i, func(_ context.Context, visit func(driver.Metadata, int64, *driver.NativeKey) error) error {
		if err := visit(first, 123, nil); err != nil {
			return err
		}
		return context.DeadlineExceeded // fetching the next page failed
	}, func() { changed = true })
	rows := listing(t, st, "", false)
	require.That(t, errors.Is(err, context.DeadlineExceeded) && changed && len(rows) == 1 && rows[0].Activity == 123, err, changed, rows)
}

func TestAliasObservationPrecedesOwnerProbe(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := testStore(t, "")
	sc := NewScanner(scanRegistry(t, &scanDriver{}, &scanDriver{}), st, nil)
	owner, alias := sc.registry.Instances()[0], sc.registry.Instances()[1]
	m := native("ns", "shared", "/project")
	observe(t, st, owner.ID, m)
	token, err := st.BeginScan(ctx, owner.ID, "ns")
	require.NoError(t, err)
	require.NoError(t, st.FinishScan(ctx, token, true))
	defer st.releaseScan(token)
	err = sc.scan(ctx, alias, func(_ context.Context, visit func(driver.Metadata, int64, *driver.NativeKey) error) error {
		if err := visit(m, 0, nil); err != nil {
			return err
		}
		missing, err := st.NoteMissing(ctx, token, m.Key, driver.ErrNotFound)
		require.That(t, !missing, "owner probe overrode a positive alias observation")
		return err
	}, func() {})
	require.NoError(t, err)
}

func TestWalkParentConflictKeepsIndependentLinks(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := testStore(t, "")
	sc := NewScanner(scanRegistry(t, &scanDriver{}), st, nil)
	i := sc.registry.Instances()[0]
	old, parent := native("ns", "old", "/p"), native("ns", "parent", "/p")
	conflict, child := native("ns", "conflict", "/p"), native("ns", "child", "/p")
	observe(t, st, i.ID, old)
	p := observe(t, st, i.ID, parent)
	observe(t, st, i.ID, conflict)
	_, err := st.NoteParent(ctx, conflict.Key, old.Key)
	require.NoError(t, err)
	err = sc.scan(ctx, i, func(_ context.Context, visit func(driver.Metadata, int64, *driver.NativeKey) error) error {
		if err := visit(conflict, 0, &parent.Key); err != nil {
			return err
		}
		return visit(child, 0, &parent.Key)
	}, func() {})
	require.That(t, errors.Is(err, ErrConflict), err)
	got, err := st.Resolve(ctx, child.Key)
	require.That(t, err == nil && got.ParentID == p.ID, got, err)
}

func TestMultiBackendScannerEvidence(t *testing.T) {
	t.Parallel()
	st := testStore(t, "")
	a, b := native("ns", "a", "/p"), native("ns", "b", "/q")
	pass := 0
	probes := 0
	d := &scanDriver{page: func(_ context.Context, c string) (driver.Page, error) {
		if pass == 3 {
			return driver.Page{}, nil
		}
		if pass == 1 {
			a, b = b, a
			defer func() { a, b = b, a }()
		}
		if c == "" {
			return driver.Page{Entries: []driver.Metadata{a}, Next: "page"}, nil
		}
		if pass == 2 {
			return driver.Page{Next: "page"}, nil
		}
		return driver.Page{Entries: []driver.Metadata{b}}, nil
	}, probe: func(_ context.Context, k driver.NativeKey) error {
		probes++
		if k.ID == "a" {
			return driver.ErrNotFound
		}
		return context.DeadlineExceeded
	}}
	s := NewScanner(scanRegistry(t, d), st, nil)
	i := s.registry.Instances()[0]
	ctx := t.Context()
	for pass = 0; pass < 4; pass++ {
		changed := 0
		err := s.scan(ctx, i, nil, func() { changed++ })
		switch pass {
		case 0:
			require.That(t, err == nil && changed != 0 && len(listing(t, st, "", false)) == 2, changed, err)
		case 1:
			require.That(t, err == nil && changed == 0, "reorder must be quiet", changed, err)
		case 2:
			require.That(t, errors.Is(err, errCursorCycle) && probes == 0, "incomplete scan is not missing evidence", err, probes)
		case 3:
			require.That(t, errors.Is(err, context.DeadlineExceeded) && probes == 2, "need targeted evidence", err, probes)
		}
	}
	for _, m := range []driver.Metadata{a, b} {
		l, e := st.Resolve(ctx, m.Key)
		require.NoError(t, e)
		cur, e := st.NativeRef(ctx, l.ID)
		require.That(t, e == nil && (m.Key.ID == "a") == (cur.Availability == "missing"), cur, e)
	}
}

func TestMultiBackendScannerBoundAndCancel(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{}, 20)
	var running, peak atomic.Int32
	d := &scanDriver{page: func(c context.Context, _ string) (driver.Page, error) {
		n := running.Add(1)
		defer running.Add(-1)
		for p := peak.Load(); p < n && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		entered <- struct{}{}
		<-c.Done()
		return driver.Page{}, c.Err()
	}}
	r := scanRegistry(t, d, d, d, d, d, d, d)
	s := NewScanner(r, testStore(t, ""), nil)
	s.Start(t.Context())
	defer s.Close()
	for range scanConcurrency {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("workers did not start")
		}
	}
	for range 100 {
		s.Refresh()
	}
	s.Close()
	if int(peak.Load()) != scanConcurrency || running.Load() != 0 || len(entered) != 0 {
		t.Fatal(peak.Load(), running.Load(), len(entered))
	}
}

func TestMultiBackendScannerScheduling(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// Block pass one until 100 invalidations arrive. One replay suffices;
		// backend timeouts retry with backoff and quiet successes go back to 60s.
		var calls, changes atomic.Int32
		enter := make(chan struct{})
		release := make(chan struct{})
		d := &scanDriver{page: func(ctx context.Context, _ string) (driver.Page, error) {
			switch calls.Add(1) {
			case 1:
				close(enter)
				select {
				case <-ctx.Done():
					return driver.Page{}, ctx.Err()
				case <-release:
				}
			case 2, 3:
				return driver.Page{}, context.DeadlineExceeded
			}
			return driver.Page{}, nil
		}}
		s := NewScanner(scanRegistry(t, d), nil, func() { changes.Add(1) })
		s.Start(t.Context())
		defer s.Close()
		<-enter
		for range 100 {
			s.Refresh()
		}
		close(release)
		synctest.Wait()
		if calls.Load() != 2 || s.Status()[0].State != "timeout" {
			t.Fatal(calls.Load(), s.Status())
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if calls.Load() != 3 {
			t.Fatal(calls.Load())
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if calls.Load() != 4 || !s.Status()[0].Complete {
			t.Fatal(calls.Load(), s.Status())
		}
		time.Sleep(time.Second)
		synctest.Wait()
		before := changes.Load()
		time.Sleep(60 * time.Second)
		synctest.Wait()
		if calls.Load() != 5 || changes.Load() != before {
			t.Fatal("unchanged scan should be silent", calls.Load(), changes.Load(), before)
		}
	})
}

func TestMultiBackendScannerRecovers(t *testing.T) {
	t.Parallel()
	var calls atomic.Uint32
	d := &scanDriver{page: func(context.Context, string) (driver.Page, error) {
		if calls.Add(1) == 1 {
			return driver.Page{}, context.DeadlineExceeded
		}
		return driver.Page{}, nil
	}}
	updates := make(chan struct{}, 10)
	s := NewScanner(scanRegistry(t, d), testStore(t, ""), func() { updates <- struct{}{} })
	s.Start(t.Context())
	defer s.Close()
	wait := func() {
		t.Helper()
		select {
		case <-updates:
		case <-time.After(3 * time.Second):
			t.Fatal("missing status notification")
		}
	}
	wait()
	x := s.Status()[0]
	require.That(t, !x.Complete && x.State == "timeout", x)
	s.Refresh()
	wait()
	x = s.Status()[0]
	require.That(t, x.Complete && x.State == "available", x)
}

type nsScanDriver struct {
	scanDriver
	ns string
}

func (d *nsScanDriver) Namespace() string { return d.ns }

func TestScannerRejectsMismatchedOrEmptyNamespace(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, driverNS, keyNS string
		emptyPage             bool
	}{
		{"empty-driver-ns", "", "ns", false},
		{"empty-driver-ns-empty-discover", "", "", true},
		{"mismatched-key-ns", "declared", "other", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := testStore(t, "")
			existing := native("old-ns", "existing", "/p")
			if tc.emptyPage {
				observe(t, st, "inst", existing)
			}
			discovered, probed := 0, 0
			d := &nsScanDriver{
				ns: tc.driverNS,
				scanDriver: scanDriver{
					page: func(context.Context, string) (driver.Page, error) {
						discovered++
						if tc.emptyPage {
							return driver.Page{}, nil
						}
						return driver.Page{Entries: []driver.Metadata{native(tc.keyNS, "a", "/p")}}, nil
					},
					probe: func(context.Context, driver.NativeKey) error {
						probed++
						return driver.ErrNotFound
					},
				},
			}
			r, err := driver.NewRegistry(driver.Instance{ID: "inst", Kind: "test", Driver: d})
			require.NoError(t, err)
			s := NewScanner(r, st, nil)
			err = s.scan(t.Context(), r.Instances()[0], nil, func() { t.Fatal("unexpected change") })
			require.That(t, errors.Is(err, driver.ErrHistory), err)
			if tc.emptyPage {
				require.That(t, discovered == 0 && probed == 0, discovered, probed)
				l, err := st.Resolve(t.Context(), existing.Key)
				require.NoError(t, err)
				ref, err := st.NativeRef(t.Context(), l.ID)
				require.That(t, err == nil && ref.Availability == "available", ref, err)
			} else {
				require.That(t, len(listing(t, st, "", false)) == 0, "unexpected indexed row")
			}
		})
	}
}

func TestScannerOnlyScansDeclaredNamespace(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := testStore(t, "")
	oldEntry := native("old-ns", "old-1", "/p")
	curEntry := native("new-ns", "cur-1", "/p")
	observe(t, st, "inst", oldEntry)
	observe(t, st, "inst", curEntry)

	var probed []driver.NativeKey
	d := &nsScanDriver{
		ns: "new-ns",
		scanDriver: scanDriver{
			page: func(context.Context, string) (driver.Page, error) {
				return driver.Page{}, nil
			},
			probe: func(_ context.Context, k driver.NativeKey) error {
				probed = append(probed, k)
				return driver.ErrNotFound
			},
		},
	}
	r, err := driver.NewRegistry(driver.Instance{ID: "inst", Kind: "test", Driver: d})
	require.NoError(t, err)
	s := NewScanner(r, st, nil)
	require.NoError(t, s.scan(ctx, r.Instances()[0], nil, func() {}))
	require.That(t, len(probed) == 1 && probed[0] == curEntry.Key, "probed outside declared namespace", probed)

	oldLogical, err := st.Resolve(ctx, oldEntry.Key)
	require.NoError(t, err)
	oldRef, err := st.NativeRef(ctx, oldLogical.ID)
	require.That(t, err == nil && oldRef.Availability == "available", "old namespace mutated", oldRef, err)

	curLogical, err := st.Resolve(ctx, curEntry.Key)
	require.NoError(t, err)
	curRef, err := st.NativeRef(ctx, curLogical.ID)
	require.That(t, err == nil && curRef.Availability == "missing", "declared namespace not marked missing", curRef, err)
}
