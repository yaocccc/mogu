//go:build !windows

package statefile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func renameSynced(from, to string) error {
	dir, err := os.Open(filepath.Dir(to))
	if err != nil {
		return err
	}
	if err = os.Rename(from, to); err == nil {
		if err = dir.Sync(); err != nil {
			err = fmt.Errorf("file replaced but directory sync failed: %w", err)
		}
	}
	return errors.Join(err, dir.Close())
}
