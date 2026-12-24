//go:build darwin

package procutil

import "golang.org/x/sys/unix"

// ObserveExit watches the unreaped child leader pid via kqueue NOTE_EXIT so
// leader exit is observed even if a descendant inherited stdout.
func ObserveExit(pid int, done <-chan struct{}) error {
	if pid <= 0 {
		<-done
		return nil
	}
	kq, err := unix.Kqueue()
	if err != nil {
		return err
	}
	defer unix.Close(kq)
	change := unix.Kevent_t{
		Ident:  uint64(pid),
		Filter: unix.EVFILT_PROC,
		Flags:  unix.EV_ADD | unix.EV_ONESHOT,
		Fflags: unix.NOTE_EXIT,
	}
	var events [1]unix.Kevent_t
	for {
		_, err = unix.Kevent(kq, []unix.Kevent_t{change}, events[:], nil)
		if err != unix.EINTR {
			return nil
		}
	}
}
