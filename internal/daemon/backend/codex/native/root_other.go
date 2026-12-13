//go:build !unix

package native

import "os"

// No verified storage root ownership checks on this platform.
func canonicalRoot(string) (string, error)            { return "", ErrOwnership }
func checkedRoot(string) (os.FileInfo, string, error) { return nil, "", ErrOwnership }
