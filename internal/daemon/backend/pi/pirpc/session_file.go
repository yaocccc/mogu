package pirpc

import (
	"context"
	"os"
	"path/filepath"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// StartFresh is only for ordinary reserved Pi drafts. A lease identifies the
// descriptor created here, never a file found later at the reserved path.
func StartFresh(ctx context.Context, cfg rpc.Config, singleLink func(os.FileInfo) bool, recordLease func(os.FileInfo) error) (*rpc.Client, os.FileInfo, error) {
	var selected os.FileInfo
	cfg.CreateSession = func(created os.FileInfo) error {
		selected = created
		if !created.Mode().IsRegular() || created.Size() != 0 || !singleLink(created) {
			return driver.ErrHistory
		}
		check := func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			dir := filepath.Dir(cfg.SessionFile)
			resolved, err := filepath.EvalSymlinks(dir)
			if err != nil || resolved != dir {
				return driver.ErrHistory
			}
			st, err := os.Lstat(cfg.SessionFile)
			if err != nil || !st.Mode().IsRegular() || !singleLink(st) || !session.SameFileVersion(created, st) {
				return driver.ErrHistory
			}
			return nil
		}
		if err := check(); err != nil {
			return err
		}
		if err := recordLease(created); err != nil {
			return err
		}
		return check()
	}
	c, err := rpc.Start(cfg)
	return c, selected, err
}
