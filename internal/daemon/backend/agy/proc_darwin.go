//go:build darwin

package agy

import "golang.org/x/sys/unix"

// Register on our unreaped leader rather than stdout EOF.
func observeExit(c *Client) {
	kq, err := unix.Kqueue()
	if err != nil {
		c.stop(ErrClosed)
		return
	}
	defer unix.Close(kq)
	change := unix.Kevent_t{
		Ident:  uint64(c.cmd.Process.Pid),
		Filter: unix.EVFILT_PROC,
		Flags:  unix.EV_ADD | unix.EV_ONESHOT,
		Fflags: unix.NOTE_EXIT,
	}
	var events [1]unix.Kevent_t
	for {
		_, err = unix.Kevent(kq, []unix.Kevent_t{change}, events[:], nil)
		if err != unix.EINTR {
			return
		}
	}
}
