//go:build unix

package agy

import (
	"errors"
	"os/exec"
	"syscall"
)

func configureProc(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

func killGroup(cmd *exec.Cmd) error {
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return errors.New("agy acp process group cleanup uncertain")
	}
	return nil
}
