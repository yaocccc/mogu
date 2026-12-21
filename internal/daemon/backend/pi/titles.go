package pi

import (
	"bufio"
	"context"
	"os"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
)

func (d *Driver) ReadTitles(ctx context.Context, page []driver.TitleRequest) map[driver.NativeKey]driver.Title {
	out := make(map[driver.NativeKey]driver.Title)
	for _, req := range page {
		if ctx.Err() != nil {
			break
		}
		if t, ok := d.fileTitle(req, session.ReadFileSummary); ok {
			out[req.Key] = t
		}
	}
	return out
}

// CachedTitle answers from memory for the catalog activity last verified
// by ReadTitles. It never opens the file.
func (d *Driver) CachedTitle(req driver.TitleRequest) (driver.Title, bool) {
	if _, _, e := d.locator(req.Key); e != nil {
		return driver.Title{}, false
	}
	return d.titles.Cached(req)
}

var _ driver.CachedTitleReader = (*Driver)(nil)

func (d *Driver) fileTitle(req driver.TitleRequest, scan func(*os.File, string, string, os.FileInfo) (session.Summary, error)) (driver.Title, bool) {
	_, rel, e := d.locator(req.Key)
	if e != nil {
		return driver.Title{}, false
	}
	f, st, e := d.openFile(rel)
	if e != nil {
		return driver.Title{}, false
	}
	defer f.Close()
	h, e := header(bufio.NewReaderSize(f, 512))
	if e != nil || !shared.SingleLink(st) || !d.matches(req.Key, rel, h.ID, st) || h.Cwd != req.CWD {
		return driver.Title{}, false
	}
	// The key binds the inode; the exact version adds nanosecond mtime and size.
	version := st.ModTime().UnixNano()
	if t, ok := d.titles.Get(req, version, st.Size()); ok {
		return t, true
	}
	if _, e = f.Seek(0, 0); e != nil {
		return driver.Title{}, false
	}
	v, e := scan(f, filepath.Join(d.root, rel), req.CWD, st)
	if e != nil || v.ID != req.Key.ID || v.Cwd != req.CWD {
		return driver.Title{}, false
	}
	// A fork's first record may be inherited, not an input to the child.
	if v.ParentSession != "" {
		v.FirstMessage = ""
	}
	t := driver.DisplayTitle(v.Name, v.FirstMessage)
	d.titles.Put(req, version, st.Size(), t)
	return t, true
}
