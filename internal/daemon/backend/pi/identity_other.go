//go:build !unix

package pi

import (
	"errors"
	"os"
)

func fileIdentity(os.FileInfo) (string, error) {
	return "", errors.New("stable Pi file identity is unsupported on this platform")
}
