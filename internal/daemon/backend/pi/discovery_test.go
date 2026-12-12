package pi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendPiIncrementalHeaders(t *testing.T) {
	f := setup(t)
	dir := filepath.Dir(f.file)
	outside := filepath.Join(f.root, "not-in-store.jsonl")
	write(t, outside, hdr("outside", f.cwd), rec("a", "", "outside"))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "link.jsonl")))
	write(t, filepath.Join(dir, "header-only.jsonl"), hdr("shell", f.cwd))
	write(t, filepath.Join(dir, "worker.jsonl"), map[string]string{"type": "worker_transcript_header", "id": "worker"}, rec("x", "", "worker"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "empty.jsonl"), nil, 0600))
	child := filepath.Join(dir, "a-child.jsonl")
	write(t, child, map[string]any{"type": "session", "id": "child", "cwd": f.cwd, "parentSession": f.file, "piGouiFork": map[string]any{"version": 1, "sourceId": f.k.ID}}, rec("c", "", "child"))
	count := 0
	scan := f.d.metadataWalk(func(rel string) (discovered, error) { count++; return f.d.inspectDiscovery(rel) })
	parent := driver.NativeKey{}
	read := func(m driver.Metadata, at int64, p *driver.NativeKey) error {
		require.That(t, at > 0, at)
		switch m.Key.ID {
		case f.k.ID:
		case "child":
			if p != nil {
				parent = *p
			}
		default:
			t.Fatalf("discovered shell or symlink: %s", m.Key.ID)
		}
		return nil
	}
	if e := scan(t.Context(), read); e != nil || count != 5 || parent != f.k {
		t.Fatal(count, parent, e)
	}
	if e := scan(t.Context(), read); e != nil || count != 5 {
		t.Fatal("unchanged headers reopened", count, e)
	}
	write(t, child, map[string]any{"type": "session", "id": "child", "cwd": f.cwd, "parentSession": outside, "piGouiFork": map[string]any{"version": 1, "sourceId": "outside"}}, rec("c", "", "new child"))
	parent = driver.NativeKey{}
	if e := scan(t.Context(), read); e != nil || count != 6 || parent.ID != "" {
		t.Fatal(count, parent, e)
	}
	if p, e := f.d.Discover(t.Context(), ""); e != nil || len(p.Entries) != 2 {
		t.Fatal(p, e)
	}
}
func TestPiDiscoverySkipsOnlyObservationLedger(t *testing.T) {
	f := setup(t)
	dir := filepath.Join(filepath.Dir(f.file), "sol-pi", "id", "observation-pack")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ledger.jsonl"), []byte(strings.Repeat("x", 70<<10)), 0600))
	write(t, filepath.Join(dir, "nested.jsonl"), hdr("nested", f.cwd), rec("b", "", "nested"))
	write(t, filepath.Join(filepath.Dir(f.file), "ledger.jsonl"), hdr("ledger", f.cwd), rec("c", "", "native"))
	p, err := f.d.Discover(t.Context(), "")
	require.Thatf(t, err == nil && len(p.Entries) == 3, "paged discovery: count=%d err=%v", len(p.Entries), err)
	count := 0
	err = f.d.NewMetadataWalk()(t.Context(), func(driver.Metadata, int64, *driver.NativeKey) error {
		count++
		return nil
	})
	require.Thatf(t, err == nil && count == 3, "incremental discovery: count=%d err=%v", count, err)
}

func TestMultiBackendPiPartialDiscovery(t *testing.T) {
	f := setup(t)
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(f.file), "a.jsonl"), []byte("bad header\n"), 0600))
	seen := false
	e := f.d.NewMetadataWalk()(t.Context(), func(m driver.Metadata, _ int64, _ *driver.NativeKey) error { seen = seen || m.Key == f.k; return nil })
	require.That(t, errors.Is(e, driver.ErrHistory) && seen, "malformed header concealed other histories or claimed completion", seen, e)
}
func TestMultiBackendPiTargetedProbe(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	require.NoError(t, f.d.ProbeMetadata(ctx, f.k))
	require.NoError(t, os.Rename(f.file, f.file+".original"))
	if e := f.d.ProbeMetadata(ctx, f.k); !errors.Is(e, driver.ErrNotFound) {
		t.Fatal(e)
	}
	write(t, f.file, hdr(f.k.ID, f.cwd), rec("r", "", "replacement"))
	if e := f.d.ProbeMetadata(ctx, f.k); !errors.Is(e, driver.ErrHistory) {
		t.Fatal("replacement must not count as absent", e)
	}
	require.NoError(t, os.Rename(f.d.root, f.d.root+"-offline"))
	if e := f.d.ProbeMetadata(ctx, f.k); errors.Is(e, driver.ErrNotFound) || e == nil {
		t.Fatal("offline root presented as missing individual file", e)
	}
}
func TestMultiBackendPiDiscoveryCancellation(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	names := []string{}
	e := f.d.NewMetadataWalk()(ctx, func(m driver.Metadata, _ int64, _ *driver.NativeKey) error {
		names = append(names, m.Key.ID)
		cancel()
		return ctx.Err()
	})
	require.That(t, errors.Is(e, context.Canceled) && strings.Join(names, ",") == f.k.ID, names, e)
}
