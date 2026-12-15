//go:build unix

package codex

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

// CachedTitle starts no metadata process (bin is empty here), honors the
// catalog update time and storage scope, and is cleared by Forget.
func TestCodexCachedTitleIsMemoryOnly(t *testing.T) {
	root := filepath.Join(t.TempDir(), "codex")
	require.NoError(t, os.Mkdir(root, 0700))
	s, err := native.NewScope(root, "")
	require.NoError(t, err)
	k, err := s.Key("thread")
	require.NoError(t, err)
	d := &Driver{scope: s}
	req := driver.TitleRequest{Key: k, CWD: "/cwd", Modified: 1000}
	_, ok := d.CachedTitle(req)
	require.That(t, !ok, "cold hit")
	d.titles.Put(req, req.Modified, 0, driver.Title{Name: "named"})
	got, ok := d.CachedTitle(req)
	require.That(t, ok && got.Name == "named", got)
	newer := req
	newer.Modified = 2000
	_, ok = d.CachedTitle(newer)
	require.That(t, !ok, "updated thread hit")
	foreign := req
	foreign.Key.Namespace = "other"
	d.titles.Put(foreign, foreign.Modified, 0, driver.Title{Name: "foreign"})
	_, ok = d.CachedTitle(foreign)
	require.That(t, !ok, "out-of-scope key hit")
	// Memory only: a moved root does not affect the cached lookup, but a
	// native read still verifies the storage scope and refuses.
	require.NoError(t, os.Rename(root, root+".moved"))
	got, ok = d.CachedTitle(req)
	require.That(t, ok && got.Name == "named", "cached lookup touched the root", got)
	for _, bad := range []driver.NativeKey{{Kind: "pi", Namespace: k.Namespace, ID: k.ID}, {Kind: "codex", Namespace: k.Namespace, ID: ""}, {Kind: "codex", Namespace: k.Namespace, ID: k.ID, Discriminator: "x"}} {
		d.titles.Put(driver.TitleRequest{Key: bad, CWD: "/cwd", Modified: 1000}, 1000, 0, driver.Title{Name: "bad"})
		_, ok = d.CachedTitle(driver.TitleRequest{Key: bad, CWD: "/cwd", Modified: 1000})
		require.That(t, !ok, "invalid key hit", bad)
	}
	_, ok = d.CachedTitle(driver.TitleRequest{Key: k, Modified: 1000})
	require.That(t, !ok, "empty cwd hit")
	read := d.ReadTitles(t.Context(), []driver.TitleRequest{req})
	require.That(t, len(read) == 0, "native read skipped scope check", read)
	require.NoError(t, os.Rename(root+".moved", root))
	d.titles.Forget(k)
	_, ok = d.CachedTitle(req)
	require.That(t, !ok, "Forget kept title")
}
