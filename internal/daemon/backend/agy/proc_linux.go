//go:build linux

package agy

import "golang.org/x/sys/unix"

// Detect leader exit even if a descendant inherited stdout. WNOWAIT pins the
// PID/PGID until killGroup signals the process group.
func observeExit(c *Client) {
	for {
		err := unix.Waitid(unix.P_PID, c.cmd.Process.Pid, &unix.Siginfo{}, unix.WEXITED|unix.WNOWAIT, nil)
		if err != unix.EINTR {
			return
		}
	}
}
