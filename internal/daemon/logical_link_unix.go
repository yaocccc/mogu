//go:build unix

package daemon

import (
	"os"
	"syscall"
)

// Legacy Pi keys include a locator as well as an inode. A multiply-linked
// file could otherwise be opened under a fresh key, bypassing its owner.
func singleNativeLink(st os.FileInfo) bool {
	v, ok := st.Sys().(*syscall.Stat_t)
	return ok && v.Nlink == 1
}
