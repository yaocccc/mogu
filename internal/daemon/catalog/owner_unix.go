//go:build unix

package catalog

import (
	"os"
	"syscall"
)

func ownership(st os.FileInfo) (own, root bool, nlink uint64) {
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return
	}
	return s.Uid == uint32(os.Geteuid()), s.Uid == 0, uint64(s.Nlink)
}
