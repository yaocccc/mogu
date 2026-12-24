//go:build linux

package pi

import (
	"os"
	"syscall"
)

// Compare stable stat metadata directly without reflection, excluding Atim so
// read-only title or history scans do not invalidate cached discovery headers.
func sameFileMetadata(a, b os.FileInfo) bool {
	sa, okA := a.Sys().(*syscall.Stat_t)
	sb, okB := b.Sys().(*syscall.Stat_t)
	if !okA || !okB {
		return false
	}
	return sa.Dev == sb.Dev && sa.Ino == sb.Ino && sa.Nlink == sb.Nlink &&
		sa.Mode == sb.Mode && sa.Uid == sb.Uid && sa.Gid == sb.Gid &&
		sa.Size == sb.Size && sa.Blocks == sb.Blocks &&
		sa.Mtim == sb.Mtim && sa.Ctim == sb.Ctim
}
