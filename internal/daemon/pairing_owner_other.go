//go:build !unix

package daemon

import "io/fs"

// ownedByUser cannot check ownership here; permission bits still apply.
func ownedByUser(fs.FileInfo) bool { return true }
