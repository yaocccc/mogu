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
	t.Parallel()
	f := setup(t)
	dir := filepath.Dir(f.file)
	outside := filepath.Join(f.root, "not-in-store.jsonl")
	write(t, outside, hdr("outside", f.cwd), rec("a", "", "outside"))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "link.jsonl")))
	write(t, filepath.Join(dir, "header-only.jsonl"), hdr("shell", f.cwd))
	write(t, filepath.Join(dir, "other.jsonl"), map[string]string{"type": "audit", "id": "other"}, rec("x", "", "not a session"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "empty.jsonl"), nil, 0600))
	child := filepath.Join(dir, "a-child.jsonl")
	write(t, child, map[string]any{"type": "session", "id": "child", "cwd": f.cwd, "parentSession": f.file, "moguFork": map[string]any{"version": 1, "sourceId": f.k.ID}}, rec("c", "", "child"))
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
	e := scan(t.Context(), read)
	require.That(t, e == nil && count == 5 && parent == f.k, count, parent, e)
	e = scan(t.Context(), read)
	require.That(t, e == nil && count == 5, "unchanged headers reopened", count, e)
	write(t, child, map[string]any{"type": "session", "id": "child", "cwd": f.cwd, "parentSession": outside, "moguFork": map[string]any{"version": 1, "sourceId": "outside"}}, rec("c", "", "new child"))
	parent = driver.NativeKey{}
	e = scan(t.Context(), read)
	require.That(t, e == nil && count == 6 && parent.ID == "", count, parent, e)
	p, e := f.d.Discover(t.Context(), "")
	require.That(t, e == nil && len(p.Entries) == 2, p, e)
}
func TestPiDiscoveryRecognizesSessionsByHeader(t *testing.T) {
	t.Parallel()
	f := setup(t)
	dir := filepath.Join(filepath.Dir(f.file), "extra", "id", "logs")
	require.NoError(t, os.MkdirAll(dir, 0700))
	for name, prefix := range map[string]string{
		"events": `{"type":"audit",`,
		"audit":  `{"timestamp":123,"type":"audit",`,
		"nested": `{"meta":{"type":"session","note":"` + strings.Repeat("x", 1024) + `"},"type":"audit",`,
	} {
		record := prefix + `"data":"` + strings.Repeat("x", 70<<10) + `"}`
		require.NoError(t, os.WriteFile(filepath.Join(dir, name+".jsonl"), []byte(record), 0600))
	}
	write(t, filepath.Join(dir, "records.jsonl"), map[string]string{"note": "not a session"}, hdr("hidden", f.cwd))
	write(t, filepath.Join(dir, "ledger.jsonl"), hdr("nested", f.cwd), rec("b", "", "nested"))
	write(t, filepath.Join(filepath.Dir(f.file), "ledger.jsonl"), hdr("ledger", f.cwd), rec("c", "", "native"))
	p, err := f.d.Discover(t.Context(), "")
	require.Thatf(t, err == nil && len(p.Entries) == 3, "paged discovery: count=%d err=%v", len(p.Entries), err)
	seen := map[string]bool{}
	err = f.d.NewMetadataWalk()(t.Context(), func(m driver.Metadata, _ int64, _ *driver.NativeKey) error {
		seen[m.Key.ID] = true
		return nil
	})
	require.That(t, err == nil && len(seen) == 3 && seen[f.k.ID] && seen["nested"] && seen["ledger"], seen, err)

	write(t, filepath.Join(dir, "broken.jsonl"), map[string]string{"type": "session", "cwd": f.cwd}) // missing id
	_, err = f.d.Discover(t.Context(), "")
	require.That(t, errors.Is(err, driver.ErrHistory), "malformed nested session treated as a foreign record", err)
}

func TestMultiBackendPiPartialDiscovery(t *testing.T) {
	t.Parallel()
	f := setup(t)
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(f.file), "a.jsonl"), []byte("bad header\n"), 0600))
	seen := false
	e := f.d.NewMetadataWalk()(t.Context(), func(m driver.Metadata, _ int64, _ *driver.NativeKey) error { seen = seen || m.Key == f.k; return nil })
	require.That(t, errors.Is(e, driver.ErrHistory) && seen, "malformed header concealed other histories or claimed completion", seen, e)
}
func TestMultiBackendPiTargetedProbe(t *testing.T) {
	t.Parallel()
	f := setup(t)
	ctx := t.Context()
	require.NoError(t, f.d.ProbeMetadata(ctx, f.k))
	require.NoError(t, os.Rename(f.file, f.file+".original"))
	e := f.d.ProbeMetadata(ctx, f.k)
	require.That(t, errors.Is(e, driver.ErrNotFound), e)
	write(t, f.file, hdr(f.k.ID, f.cwd), rec("r", "", "replacement"))
	e = f.d.ProbeMetadata(ctx, f.k)
	require.That(t, errors.Is(e, driver.ErrHistory), "replacement must not count as absent", e)
	require.NoError(t, os.Rename(f.d.root, f.d.root+"-offline"))
	e = f.d.ProbeMetadata(ctx, f.k)
	require.That(t, !errors.Is(e, driver.ErrNotFound) && e != nil, "offline root presented as missing individual file", e)
}
func TestMultiBackendPiDiscoveryCancellation(t *testing.T) {
	t.Parallel()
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
