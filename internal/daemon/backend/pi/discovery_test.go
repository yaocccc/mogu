package pi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func TestMultiBackendPiIncrementalHeaders(t *testing.T) {
	f := setup(t)
	dir := filepath.Dir(f.file)
	outside := filepath.Join(f.root, "not-in-store.jsonl")
	write(t, outside, hdr("outside", f.cwd), rec("a", "", "outside"))
	if e := os.Symlink(outside, filepath.Join(dir, "link.jsonl")); e != nil {
		t.Fatal(e)
	}
	write(t, filepath.Join(dir, "header-only.jsonl"), hdr("shell", f.cwd))
	write(t, filepath.Join(dir, "worker.jsonl"), map[string]string{"type": "worker_transcript_header", "id": "worker"}, rec("x", "", "worker"))
	if e := os.WriteFile(filepath.Join(dir, "empty.jsonl"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	child := filepath.Join(dir, "a-child.jsonl")
	write(t, child, map[string]any{"type": "session", "id": "child", "cwd": f.cwd, "parentSession": f.file, "piGouiFork": map[string]any{"version": 1, "sourceId": f.k.ID}}, rec("c", "", "child"))
	count := 0
	scan := f.d.metadataWalk(func(rel string) (discovered, error) { count++; return f.d.inspectDiscovery(rel) })
	parent := driver.NativeKey{}
	read := func(m driver.Metadata, at int64, p *driver.NativeKey) error {
		if at <= 0 {
			t.Fatal(at)
		}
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
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ledger.jsonl"), []byte(strings.Repeat("x", 70<<10)), 0600); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "nested.jsonl"), hdr("nested", f.cwd), rec("b", "", "nested"))
	write(t, filepath.Join(filepath.Dir(f.file), "ledger.jsonl"), hdr("ledger", f.cwd), rec("c", "", "native"))
	p, err := f.d.Discover(t.Context(), "")
	if err != nil || len(p.Entries) != 3 {
		t.Fatalf("paged discovery: count=%d err=%v", len(p.Entries), err)
	}
	count := 0
	err = f.d.NewMetadataWalk()(t.Context(), func(driver.Metadata, int64, *driver.NativeKey) error {
		count++
		return nil
	})
	if err != nil || count != 3 {
		t.Fatalf("incremental discovery: count=%d err=%v", count, err)
	}
}

func TestMultiBackendPiPartialDiscovery(t *testing.T) {
	f := setup(t)
	if e := os.WriteFile(filepath.Join(filepath.Dir(f.file), "a.jsonl"), []byte("bad header\n"), 0600); e != nil {
		t.Fatal(e)
	}
	seen := false
	e := f.d.NewMetadataWalk()(t.Context(), func(m driver.Metadata, _ int64, _ *driver.NativeKey) error { seen = seen || m.Key == f.k; return nil })
	if !errors.Is(e, driver.ErrHistory) || !seen {
		t.Fatal("malformed header concealed other histories or claimed completion", seen, e)
	}
}
func TestMultiBackendPiTargetedProbe(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	if e := f.d.ProbeMetadata(ctx, f.k); e != nil {
		t.Fatal(e)
	}
	if e := os.Rename(f.file, f.file+".original"); e != nil {
		t.Fatal(e)
	}
	if e := f.d.ProbeMetadata(ctx, f.k); !errors.Is(e, driver.ErrNotFound) {
		t.Fatal(e)
	}
	write(t, f.file, hdr(f.k.ID, f.cwd), rec("r", "", "replacement"))
	if e := f.d.ProbeMetadata(ctx, f.k); !errors.Is(e, driver.ErrHistory) {
		t.Fatal("replacement must not count as absent", e)
	}
	if e := os.Rename(f.d.root, f.d.root+"-offline"); e != nil {
		t.Fatal(e)
	}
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
	if !errors.Is(e, context.Canceled) || strings.Join(names, ",") != f.k.ID {
		t.Fatal(names, e)
	}
}
