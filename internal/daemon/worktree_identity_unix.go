//go:build unix

package daemon

import (
	"encoding/hex"
	"os"
	"syscall"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
)

// Bind consent to the directory and gitfile, not mutable working files.
func (s *Server) checkoutIdentity(parent, child catalog.Logical, owner, root, common string, checkout, marker os.FileInfo) string {
	tree, ok := checkout.Sys().(*syscall.Stat_t)
	file, valid := marker.Sys().(*syscall.Stat_t)
	if !ok || !valid {
		return ""
	}
	key := marshal([]any{parent.ID, child.ID, child.Created, owner, root, common, child.CWD,
		tree.Dev, tree.Ino, file.Dev, file.Ino, marker.Size(), marker.ModTime().UnixNano()})
	return hex.EncodeToString(s.index.Digest(key))
}
