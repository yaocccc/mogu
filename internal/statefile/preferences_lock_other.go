//go:build (!unix && !windows) || aix

package statefile

import (
	"errors"
	"fmt"
	"os"
	"time"
)

// Same protocol as pi-goui lockFrontend on other systems: mkdir <lock>.d,
// never removing another writer's lock even if it appears stale.
func LockPreferences(path string) (func() error, error) {
	dir := path + ".d"
	deadline := time.Now().Add(preferenceLockWait)
	for {
		err := os.Mkdir(dir, 0700)
		if err == nil {
			info, err := os.Lstat(dir)
			if err != nil {
				return nil, err
			}
			return func() error {
				now, err := os.Lstat(dir)
				if err != nil {
					return err
				}
				if !os.SameFile(info, now) {
					return fmt.Errorf("settings lock replaced: %s", dir)
				}
				return os.Remove(dir)
			}, nil
		}
		if !errors.Is(err, os.ErrExist) || time.Now().After(deadline) {
			return nil, fmt.Errorf("acquiring settings lock: %w", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
