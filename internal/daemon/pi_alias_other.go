//go:build !unix

package daemon

import "os"

func legacyInode(os.FileInfo) string { return "" }
