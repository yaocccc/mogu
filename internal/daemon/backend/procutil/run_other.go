//go:build !linux

package procutil

import (
	"os/exec"
	"time"
)

// RunGroup retains cancellation-only group cleanup outside Linux. Without
// a non-reaping exit check, don't signal the group after cmd.Run returns.
func RunGroup(cmd *exec.Cmd, waitDelay time.Duration) error {
	if err := SetGroup(cmd); err != nil {
		return err
	}
	cmd.Cancel = func() error { return KillGroup(cmd) }
	cmd.WaitDelay = waitDelay
	return cmd.Run()
}
