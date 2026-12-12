//go:build unix

package pi

import (
	"fmt"
	"os"
	"syscall"
)

// SingleLink rejects files that can be reached under a second locator.
func SingleLink(st os.FileInfo) bool {
	v, ok := st.Sys().(*syscall.Stat_t)
	return ok && v.Nlink == 1
}

func fileIdentity(st os.FileInfo) (string, error) {
	v, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return "", fmt.Errorf("Pi session filesystem has no stable inode")
	}
	return fmt.Sprintf("%x.%x", v.Dev, v.Ino), nil
}
