//go:build unix

package pi

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestColdTitleReadsBodyOnlyOnVersionChange(t *testing.T) {
	t.Parallel()
	f := setup(t)
	req := driver.TitleRequest{Key: f.k, CWD: f.cwd}
	scans := 0
	scan := func(file *os.File, path, cwd string, st os.FileInfo) (session.Summary, error) {
		scans++
		return session.ReadFileSummary(file, path, cwd, st)
	}
	check := func(want string, n int) {
		t.Helper()
		title, ok := f.d.fileTitle(req, scan)
		require.Thatf(t, ok && title.FirstMessage == want && scans == n, "title=%+v scans=%d", title, scans)
	}
	check("native seed", 1)
	check("native seed", 1)
	write(t, f.file, hdr("seed-id", f.cwd), rec("a", "", "new longer seed"))
	check("new longer seed", 2)
	write(t, f.file, hdr("replaced", f.cwd), rec("a", "", "different identity"))
	_, ok := f.d.fileTitle(req, scan)
	require.That(t, !ok && scans == 2, "accepted mismatched header")
}

// A replacement inode with identical content, size and mtime is a
// different native key and must not reuse the cached title.
func TestColdTitleRejectsReplacedInode(t *testing.T) {
	t.Parallel()
	f := setup(t)
	req := driver.TitleRequest{Key: f.k, CWD: f.cwd}
	_, ok := f.d.fileTitle(req, session.ReadFileSummary)
	require.That(t, ok, "seed title")
	st, err := os.Stat(f.file)
	require.NoError(t, err)
	tmp := f.file + ".tmp"
	write(t, tmp, hdr("seed-id", f.cwd), rec("a", "", "native seed"))
	require.NoError(t, os.Chtimes(tmp, st.ModTime(), st.ModTime()))
	require.NoError(t, os.Rename(tmp, f.file))
	_, ok = f.d.fileTitle(req, session.ReadFileSummary)
	require.That(t, !ok, "replaced inode reused title")
}

func TestCachedTitleIsMemoryOnlyAndFollowsDiscovery(t *testing.T) {
	t.Parallel()
	f := setup(t)
	req := driver.TitleRequest{Key: f.k, CWD: f.cwd, Modified: 42}
	_, ok := f.d.CachedTitle(req)
	require.That(t, !ok, "cold cache hit")
	got := f.d.ReadTitles(t.Context(), []driver.TitleRequest{req})
	require.That(t, got[f.k].FirstMessage == "native seed", "read", got)
	walk := f.d.NewMetadataWalk()
	none := func(driver.Metadata, int64, *driver.NativeKey) error { return nil }
	require.NoError(t, walk(context.Background(), none))
	// Unchanged discovery keeps the entry; a removed file proves no I/O.
	data, err := os.ReadFile(f.file)
	require.NoError(t, err)
	require.NoError(t, os.Remove(f.file))
	title, ok := f.d.CachedTitle(req)
	require.That(t, ok && title.FirstMessage == "native seed", "memory read", title, ok)
	_, ok = f.d.CachedTitle(driver.TitleRequest{Key: f.k, CWD: f.cwd, Modified: 43})
	require.That(t, !ok, "different catalog activity hit")
	// Same path, new inode: discovery drops the old version's title.
	require.NoError(t, os.WriteFile(f.file, data, 0600))
	require.NoError(t, walk(context.Background(), none))
	_, ok = f.d.CachedTitle(req)
	require.That(t, !ok, "discovered version change kept stale title")
}

// Discovery re-verifies a file whose atime/ctime moved, but an unchanged
// content version keeps its title. An mtime change still drops it.
func TestDiscoveryKeepsTitleOnMetadataOnlyChange(t *testing.T) {
	t.Parallel()
	f := setup(t)
	req := driver.TitleRequest{Key: f.k, CWD: f.cwd, Modified: 42}
	walk := f.d.NewMetadataWalk()
	none := func(driver.Metadata, int64, *driver.NativeKey) error { return nil }
	require.NoError(t, walk(context.Background(), none))
	got := f.d.ReadTitles(t.Context(), []driver.TitleRequest{req})
	require.That(t, got[f.k].FirstMessage == "native seed", "read", got)
	st, err := os.Stat(f.file)
	require.NoError(t, err)
	require.NoError(t, os.Chtimes(f.file, st.ModTime().Add(time.Hour), st.ModTime()))
	require.NoError(t, walk(context.Background(), none))
	_, ok := f.d.CachedTitle(req)
	require.That(t, ok, "atime-only change dropped title")
	require.NoError(t, os.Chtimes(f.file, st.ModTime(), st.ModTime().Add(time.Second)))
	require.NoError(t, walk(context.Background(), none))
	_, ok = f.d.CachedTitle(req)
	require.That(t, !ok, "mtime change kept title")
}
