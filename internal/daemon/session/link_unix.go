//go:build unix

package session

import (
	"os"
	"syscall"
)

// SingleLink rejects files that can be reached under a second locator.
func SingleLink(st os.FileInfo) bool {
	v, ok := st.Sys().(*syscall.Stat_t)
	return ok && v.Nlink == 1
}
