//go:build unix

package rpc

import (
	"errors"
	"os/exec"
	"syscall"
)

func configure(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

// The group leader is our own unreaped child until after killOnce completes.
func killGroup(cmd *exec.Cmd) error {
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return errors.New("codex process group cleanup uncertain")
	}
	return nil
}
