// Package procutil provides shared subprocess process-group setup, cleanup,
// and leader-exit observation helpers for backend adapters.
package procutil

import (
	"errors"
	"os/exec"
	"time"
)

var (
	// ErrUnsupported reports that process-group isolation is unavailable on the current platform.
	ErrUnsupported = errors.New("process groups unavailable on this platform")
	// ErrCleanup reports that killing a subprocess process group could not be confirmed.
	ErrCleanup = errors.New("process group cleanup uncertain")
)

// SetGroupCancel puts cmd in its own process group and configures context
// cancellation to terminate the whole group with a bounded pipe-drain delay.
func SetGroupCancel(cmd *exec.Cmd, waitDelay time.Duration) error {
	if err := SetGroup(cmd); err != nil {
		return err
	}
	cmd.Cancel = func() error { return KillGroup(cmd) }
	cmd.WaitDelay = waitDelay
	return nil
}
