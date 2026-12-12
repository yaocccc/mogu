package pi

import (
	"bufio"
	"context"
	"os"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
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
	if e != nil || !SingleLink(st) || !d.matches(req.Key, rel, h.ID, st) || h.Cwd != req.CWD {
		return driver.Title{}, false
	}
	req.Modified = st.ModTime().UnixNano()
	if t, ok := d.titles.Get(req, st.Size()); ok {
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
	d.titles.Put(req, st.Size(), t)
	return t, true
}
