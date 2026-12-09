//go:build unix && !aix

package daemon

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// Same protocol as pi-goui lockFrontend: flock on <file>.lock, whose inode
// must survive atomic replacement of the protected file. Never unlink it.
func lockProjects(path string) (func() error, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	err = retryProjectLock(path, func() error {
		return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	}, func(err error) bool {
		return errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EINTR)
	})
	if err != nil {
		f.Close()
		return nil, err
	}
	return f.Close, nil
}
