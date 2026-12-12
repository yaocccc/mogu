//go:build !unix

package rpc

import (
	"errors"
	"os/exec"
)

func configure(*exec.Cmd) error {
	return errors.New("codex process groups unavailable on this platform")
}
func killGroup(*exec.Cmd) error { return errors.New("codex process group cleanup unavailable") }
