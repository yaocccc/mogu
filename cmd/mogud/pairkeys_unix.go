//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package main

import (
	"errors"
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// pollKeys reads the input only after poll(2) reports it ready, so the
// waiter needs no background reader that could outlive it.
type pollKeys struct{ f *os.File }

func fileKeys(f *os.File) keySource { return pollKeys{f} }

func (k pollKeys) wait(d time.Duration) ([]byte, error) {
	fds := []unix.PollFd{{Fd: int32(k.f.Fd()), Events: unix.POLLIN}}
	n, err := unix.Poll(fds, int(d/time.Millisecond))
	if errors.Is(err, unix.EINTR) || (err == nil && n == 0) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if fds[0].Revents&(unix.POLLIN|unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) == 0 {
		return nil, nil
	}
	buf := make([]byte, 64)
	m, err := unix.Read(int(k.f.Fd()), buf)
	if errors.Is(err, unix.EINTR) || errors.Is(err, unix.EAGAIN) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if m == 0 {
		return nil, io.EOF
	}
	return buf[:m], nil
}
