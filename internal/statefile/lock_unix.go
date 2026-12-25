//go:build unix && !aix

package statefile

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func tryLock(f *os.File) (bool, error) {
	for {
		e := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if errors.Is(e, unix.EINTR) {
			continue
		}
		return errors.Is(e, unix.EWOULDBLOCK), e
	}
}
