//go:build !unix

package pi

import (
	"errors"
	"os"
)

// Never substitute a filename or mtime for a stable inode.
func SingleLink(os.FileInfo) bool { return false }

func fileIdentity(os.FileInfo) (string, error) {
	return "", errors.New("stable Pi file identity is unsupported on this platform")
}
