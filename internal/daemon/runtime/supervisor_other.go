//go:build !linux

package runtime

import "os/exec"

func startPiCommand(cmd *exec.Cmd, _ bool) (*writerGuard, error) {
	return nil, cmd.Start()
}
