//go:build unix

package pi

import (
	"os"
	"testing"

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
