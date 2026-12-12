//go:build !unix

package catalog

import "os"

// Fail closed on filesystems where we cannot verify the owner.
func ownership(os.FileInfo) (bool, bool, bool) { return false, false, false }
