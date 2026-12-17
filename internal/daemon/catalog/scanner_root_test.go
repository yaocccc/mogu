package catalog

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

type rootedTestDriver struct {
	*scanDriver
	fingerprint string
}

func (d *rootedTestDriver) DiscoveryNamespace() string { return "ns" }
func (d *rootedTestDriver) DiscoveryFingerprint(context.Context) (string, error) {
	return d.fingerprint, nil
}
func TestRootScanOnlyProbesItsDriver(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, "")
	owned := native("ns", "first", "/work")
	previous := native("ns", "old", "/work")
	previous.Key.Kind = "other"
	alias := native("ns", "shared", "/work")
	observe(t, s, "a", owned)
	observe(t, s, "a", previous)
	observe(t, s, "b", alias)
	observe(t, s, "a", alias)
	var probes []driver.NativeKey
	d := &rootedTestDriver{scanDriver: &scanDriver{
		page:  func(context.Context, string) (driver.Page, error) { return driver.Page{}, nil },
		probe: func(_ context.Context, k driver.NativeKey) error { probes = append(probes, k); return nil },
	}, fingerprint: "root"}
	i := driver.Instance{ID: "a", Kind: "test", Driver: d}
	reg, err := driver.NewRegistry(i)
	require.NoError(t, err)
	sc := NewScanner(reg, s, nil)
	require.NoError(t, sc.scan(ctx, i, nil, func() { t.Fatal("unexpected change") }))
	require.That(t, len(probes) == 1 && probes[0] == owned.Key, "unexpected probes", probes)
}

func TestMultiBackendScannerReplacedRoot(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "private-state")
	m := native("ns", "one", "/cwd")
	d := &rootedTestDriver{scanDriver: &scanDriver{}, fingerprint: "original"}
	d.page = func(context.Context, string) (driver.Page, error) {
		return driver.Page{Entries: []driver.Metadata{m}}, nil
	}
	i := driver.Instance{ID: "test", Kind: "test", Driver: d}
	r, e := driver.NewRegistry(i)
	require.NoError(t, e)
	s, e := Open(path)
	require.NoError(t, e)
	scan := NewScanner(r, s, nil)
	e = scan.scan(ctx, i, nil, func() {})
	if ce := s.Close(); e != nil || ce != nil {
		t.Fatal(e, ce)
	}
	s = testStore(t, path)
	scan = NewScanner(r, s, nil)
	d.page = func(context.Context, string) (driver.Page, error) { return driver.Page{}, nil }
	probes := 0
	d.probe = func(context.Context, driver.NativeKey) error { probes++; return driver.ErrNotFound }
	for _, other := range []string{"", "different"} {
		d.fingerprint = other
		if e := scan.scan(ctx, i, nil, func() { t.Fatal("replacement mutated the list") }); !errors.Is(e, driver.ErrHistory) || probes != 0 {
			t.Fatal(other, probes, e)
		}
	}
	l, e := s.Resolve(ctx, m.Key)
	require.NoError(t, e)
	ms, e := s.Members(ctx, l.ID)
	require.That(t, e == nil && len(ms) == 1 && ms[0].Availability == "available", ms, e)
	d.fingerprint = "original"
	if e := scan.scan(ctx, i, nil, func() {}); e != nil || probes != 1 {
		t.Fatal("confirmed absence after restoration", probes, e)
	}
}
