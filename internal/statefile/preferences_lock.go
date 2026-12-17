//go:build (unix && !aix) || windows

package statefile

import (
	"fmt"
	"os"
)

// LockPreferences uses the same protocol as pi-goui lockFrontend:
// flock on Unix, LockFileEx on Windows. The caller releases the sidecar.
func LockPreferences(path string) (func() error, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := LockFor(f, preferenceLockWait); err != nil {
		f.Close()
		return nil, fmt.Errorf("acquiring preferences lock %s: %w", path, err)
	}
	return f.Close, nil
}
