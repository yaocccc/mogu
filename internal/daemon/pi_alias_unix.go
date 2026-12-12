//go:build unix

package daemon

import (
	"fmt"
	"os"
	"syscall"
)

// Legacy clients identify a file rather than a native key. This inode tag is
// only a candidate; the configured adapter must independently authenticate it.
func legacyInode(st os.FileInfo) string {
	if v, ok := st.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%x.%x", v.Dev, v.Ino)
	}
	return ""
}
