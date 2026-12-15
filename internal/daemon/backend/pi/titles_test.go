//go:build unix

package pi

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

func TestColdTitleReadsBodyOnlyOnVersionChange(t *testing.T) {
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
		if !ok || title.FirstMessage != want || scans != n {
			t.Fatalf("title=%+v scans=%d", title, scans)
		}
	}
	check("native seed", 1)
	check("native seed", 1)
	write(t, f.file, hdr("seed-id", f.cwd), rec("a", "", "new longer seed"))
	check("new longer seed", 2)
	write(t, f.file, hdr("replaced", f.cwd), rec("a", "", "different identity"))
	if _, ok := f.d.fileTitle(req, scan); ok || scans != 2 {
		t.Fatal("accepted mismatched header")
	}
}

// A replacement inode with identical content, size and mtime is a
// different native key and must not reuse the cached title.
func TestColdTitleRejectsReplacedInode(t *testing.T) {
	f := setup(t)
	req := driver.TitleRequest{Key: f.k, CWD: f.cwd}
	if _, ok := f.d.fileTitle(req, session.ReadFileSummary); !ok {
		t.Fatal("seed title")
	}
	st, err := os.Stat(f.file)
	if err != nil {
		t.Fatal(err)
	}
	tmp := f.file + ".tmp"
	write(t, tmp, hdr("seed-id", f.cwd), rec("a", "", "native seed"))
	if err = os.Chtimes(tmp, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(tmp, f.file); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.d.fileTitle(req, session.ReadFileSummary); ok {
		t.Fatal("replaced inode reused title")
	}
}

func TestCachedTitleIsMemoryOnlyAndFollowsDiscovery(t *testing.T) {
	f := setup(t)
	req := driver.TitleRequest{Key: f.k, CWD: f.cwd, Modified: 42}
	if _, ok := f.d.CachedTitle(req); ok {
		t.Fatal("cold cache hit")
	}
	if got := f.d.ReadTitles(t.Context(), []driver.TitleRequest{req}); got[f.k].FirstMessage != "native seed" {
		t.Fatal("read", got)
	}
	walk := f.d.NewMetadataWalk()
	none := func(driver.Metadata, int64, *driver.NativeKey) error { return nil }
	if err := walk(context.Background(), none); err != nil {
		t.Fatal(err)
	}
	// Unchanged discovery keeps the entry; a removed file proves no I/O.
	data, err := os.ReadFile(f.file)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(f.file); err != nil {
		t.Fatal(err)
	}
	if got, ok := f.d.CachedTitle(req); !ok || got.FirstMessage != "native seed" {
		t.Fatal("memory read", got, ok)
	}
	if _, ok := f.d.CachedTitle(driver.TitleRequest{Key: f.k, CWD: f.cwd, Modified: 43}); ok {
		t.Fatal("different catalog activity hit")
	}
	// Same path, new inode: discovery drops the old version's title.
	if err = os.WriteFile(f.file, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = walk(context.Background(), none); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.d.CachedTitle(req); ok {
		t.Fatal("discovered version change kept stale title")
	}
}

// Discovery re-verifies a file whose atime/ctime moved, but an unchanged
// content version keeps its title. An mtime change still drops it.
func TestDiscoveryKeepsTitleOnMetadataOnlyChange(t *testing.T) {
	f := setup(t)
	req := driver.TitleRequest{Key: f.k, CWD: f.cwd, Modified: 42}
	walk := f.d.NewMetadataWalk()
	none := func(driver.Metadata, int64, *driver.NativeKey) error { return nil }
	if err := walk(context.Background(), none); err != nil {
		t.Fatal(err)
	}
	if got := f.d.ReadTitles(t.Context(), []driver.TitleRequest{req}); got[f.k].FirstMessage != "native seed" {
		t.Fatal("read", got)
	}
	st, err := os.Stat(f.file)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(f.file, st.ModTime().Add(time.Hour), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err = walk(context.Background(), none); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.d.CachedTitle(req); !ok {
		t.Fatal("atime-only change dropped title")
	}
	if err = os.Chtimes(f.file, st.ModTime(), st.ModTime().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err = walk(context.Background(), none); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.d.CachedTitle(req); ok {
		t.Fatal("mtime change kept title")
	}
}
