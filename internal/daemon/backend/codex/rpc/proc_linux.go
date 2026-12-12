//go:build linux

package rpc

import "golang.org/x/sys/unix"

// Detect a leader exit even if a helper inherited stdout. WNOWAIT pins the
// PID/PGID until group cleanup; no delayed signal to a recycled group.
func observeExit(c *Client) {
	for {
		err := unix.Waitid(unix.P_PID, c.cmd.Process.Pid, &unix.Siginfo{}, unix.WEXITED|unix.WNOWAIT, nil)
		if err != unix.EINTR {
			break
		}
	}
	c.stop(ErrClosed)
}
