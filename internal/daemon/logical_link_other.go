//go:build !unix

package daemon

import "os"

// Like legacyInode, fail closed when file identity cannot be certified.
func singleNativeLink(os.FileInfo) bool { return false }
