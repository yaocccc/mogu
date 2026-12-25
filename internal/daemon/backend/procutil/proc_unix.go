//go:build unix

package procutil

import (
	"errors"
	"os/exec"
	"syscall"
)

// SetGroup configures cmd to run as the leader of a new Unix process group.
func SetGroup(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	return nil
}

// KillGroup sends SIGKILL to the process group led by cmd.Process.
// The group leader must remain unreaped until after KillGroup completes.
func KillGroup(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return ErrCleanup
	}
	return nil
}
