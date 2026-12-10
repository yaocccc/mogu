//go:build unix

package daemon

import (
	"io/fs"
	"os"
	"syscall"
)

// ownedByUser reports whether st belongs to the daemon's user.
func ownedByUser(st fs.FileInfo) bool {
	sys, ok := st.Sys().(*syscall.Stat_t)
	return ok && int(sys.Uid) == os.Getuid()
}
