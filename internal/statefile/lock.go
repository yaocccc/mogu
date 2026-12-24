package statefile

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

// Lock acquires an exclusive lock on an open sidecar, with cancellation
// during contention. The caller always closes the file to release it.
// Never unlink the lock inode when replacing the data it protects.
func Lock(ctx context.Context, f *os.File) error {
	for ctx.Err() == nil {
		busy, err := tryLock(f)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if !busy {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	return ctx.Err()
}

const preferenceLockWait = 2 * time.Second

// LockFor waits for a preferences lock. Take a final nonblocking attempt
// at the deadline so callers see the original OS error on contention.
func LockFor(f *os.File, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		busy, err := tryLock(f)
		left := time.Until(deadline)
		if left <= 0 || !busy && !errors.Is(err, syscall.EINTR) {
			return err
		}
		time.Sleep(min(left, 20*time.Millisecond))
	}
}
