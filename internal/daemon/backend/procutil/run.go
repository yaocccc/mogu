//go:build linux

package procutil

import (
	"errors"
	"os/exec"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// RunGroup runs a short-lived CommandContext in its own process group. The
// caller must leave reaping to RunGroup. WaitDelay bounds pipe drain even if
// a process outside the group inherited a descriptor.
func RunGroup(cmd *exec.Cmd, waitDelay time.Duration) error {
	return runGroup(cmd, waitDelay, waitLeader, KillGroup)
}

func runGroup(cmd *exec.Cmd, waitDelay time.Duration, observe func(int, int) error, kill func(*exec.Cmd) error) error {
	if err := SetGroup(cmd); err != nil {
		return err
	}
	// Cancel may run during observation or even after Process.Wait. Join any
	// in-flight signal and retire the gate before letting Wait release the PID.
	var once sync.Once
	var cleanupErr error
	stop := func(canceled bool, err error) error {
		once.Do(func() {
			if canceled {
				// Check ownership even if cancellation beats the exit observer.
				err = observe(cmd.Process.Pid, unix.WNOHANG)
			}
			if errors.Is(err, unix.ECHILD) {
				cleanupErr = ErrCleanup // No longer ours to signal.
				return
			}
			// An observer failure need not mean the leader exited. Terminate
			// it before Wait even if group signaling fails.
			if kill(cmd) != nil {
				_ = cmd.Process.Kill()
				cleanupErr = ErrCleanup
			} else if err != nil {
				cleanupErr = ErrCleanup
			}
		})
		return cleanupErr
	}
	cmd.Cancel = func() error { return stop(true, nil) }
	cmd.WaitDelay = waitDelay
	if err := cmd.Start(); err != nil {
		return err
	}
	obsErr := observe(cmd.Process.Pid, 0)
	stop(false, obsErr)
	err := cmd.Wait()
	if obsErr != nil || cleanupErr != nil {
		return errors.Join(err, ErrCleanup)
	}
	return err
}
