//go:build !unix

package daemon

import (
	"os"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
)

// Without a stable filesystem identity, do not offer delegated cleanup.
func (s *Server) checkoutIdentity(parent, child catalog.Logical, owner, root, common string, checkout, marker os.FileInfo) string {
	return ""
}
