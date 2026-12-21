//go:build unix

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
)

func runResetIndex(dir string, in io.Reader, out io.Writer) error {
	// lockState writes the PID before catalog path checks. Never let it
	// truncate a hard link to the index, its journal or an existing backup.
	st, err := os.Lstat(filepath.Join(dir, "daemon.lock"))
	if err == nil {
		stat, ok := st.Sys().(*syscall.Stat_t)
		if !ok || !st.Mode().IsRegular() || !ownedByUs(st) || stat.Nlink != 1 {
			return errors.New("invalid daemon lock file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	unlock, err := lockState(dir)
	if err != nil {
		return err
	}
	defer unlock()

	if _, err := fmt.Fprintf(out, `Reset the session index in %q?
The old index will be backed up. Nothing will be imported from it.
Rediscovery from native history will lose:
  - logical session IDs
  - index-only names
  - archive status
  - selected model and thinking level
  - parent-child relationships
  - unsettled receipts
Type RESET to continue: `, dir); err != nil {
		return err
	}
	line, err := bufio.NewReader(io.LimitReader(in, 7)).ReadString('\n')
	if err != nil || line != "RESET\n" && line != "RESET\r\n" {
		return errors.New("index reset cancelled")
	}
	backup, err := catalog.ResetIndex(dir, backend.IndexFormat())
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Session index reset. Backup:", backup)
	return nil
}
