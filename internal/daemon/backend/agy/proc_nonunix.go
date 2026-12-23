//go:build !unix

package agy

import (
	"errors"
	"os/exec"
)

func configureProc(*exec.Cmd) error {
	return errors.New("agy acp process groups unavailable on this platform")
}

func killGroup(*exec.Cmd) error {
	return errors.New("agy acp process group cleanup unavailable")
}
