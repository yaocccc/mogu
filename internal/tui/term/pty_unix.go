//go:build unix

package term

import (
	"os"

	"golang.org/x/sys/unix"
)

// creack/pty calls Fd during setup, putting the master into blocking mode.
// Re-register it with the Go poller so Close interrupts pending reads and
// writes even when a background job keeps the slave open.
func pollable(master *os.File) (*os.File, error) {
	defer master.Close()
	fd, err := unix.FcntlInt(master.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), master.Name()), nil
}
