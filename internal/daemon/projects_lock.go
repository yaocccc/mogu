//go:build (unix && !aix) || windows

package daemon

import (
	"fmt"
	"os"

	"github.com/yaocccc/mogu/internal/statefile"
)

// Same protocol as pi-goui lockFrontend: flock on Unix, LockFileEx on Windows.
func lockProjects(path string) (func() error, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := statefile.LockFor(f, projectLockWait); err != nil {
		f.Close()
		return nil, fmt.Errorf("acquiring preferences lock %s: %w", path, err)
	}
	return f.Close, nil
}
