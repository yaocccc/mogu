package daemon

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// Same protocol as pi-goui lockFrontend on Windows.
func lockProjects(path string) (func() error, error) {
	return lockProjectFile(path, func(f *os.File) error {
		return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped))
	}, func(err error) bool {
		return errors.Is(err, windows.ERROR_LOCK_VIOLATION)
	})
}
