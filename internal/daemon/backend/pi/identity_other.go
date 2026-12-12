//go:build !unix

package pi

import (
	"errors"
	"os"
)

// The runtime writer lease is Unix-only. Never substitute a filename or mtime
// for a stable inode on a platform where it cannot be authenticated.
func singleLink(os.FileInfo) bool { return false }

func fileIdentity(os.FileInfo) (string, error) {
	return "", errors.New("stable Pi file identity is unsupported on this platform")
}
