package session

import (
	"context"
	"fmt"
	"os"
	"runtime"

	"github.com/yaocccc/mogu/internal/statefile"
)

func activityLock(ctx context.Context, path string) (func(), error) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	st, se := f.Stat()
	ls, le := os.Lstat(path)
	if se != nil || le != nil || !ls.Mode().IsRegular() || !os.SameFile(st, ls) {
		f.Close()
		return nil, fmt.Errorf("invalid ledger lock")
	}
	// Project locks also support Solaris and illumos. Sharing the file
	// primitive must not enable ledger writes on either platform.
	if runtime.GOOS == "solaris" || runtime.GOOS == "illumos" {
		f.Close()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("activity ledger locking unsupported")
	}
	if err := statefile.Lock(ctx, f); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}
