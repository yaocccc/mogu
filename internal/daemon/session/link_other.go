//go:build !unix

package session

import "os"

// Never substitute a filename or mtime for a stable inode.
func SingleLink(os.FileInfo) bool { return false }
