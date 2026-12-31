//go:build !unix

package daemon

import (
	"os"
)

// Without a stable filesystem identity, do not offer delegated cleanup.
func (s *Server) checkoutFingerprint(cwd string, checkout, marker os.FileInfo) string {
	return ""
}
