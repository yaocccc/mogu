//go:build linux

package procutil

import "golang.org/x/sys/unix"

// ObserveExit waits for the child leader pid to exit without reaping it.
// WNOWAIT pins the PID/PGID until KillGroup signals the process group, even if
// a descendant inherited stdout.
func ObserveExit(pid int, done <-chan struct{}) error {
	if pid <= 0 {
		<-done
		return nil
	}
	_ = waitLeader(pid, 0)
	return nil
}

func waitLeader(pid, flags int) error {
	for {
		err := unix.Waitid(unix.P_PID, pid, &unix.Siginfo{}, unix.WEXITED|unix.WNOWAIT|flags, nil)
		if err != unix.EINTR {
			return err
		}
	}
}
