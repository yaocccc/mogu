//go:build !unix

package procutil

import "os/exec"

// SetGroup reports that Unix process groups are unavailable on this platform.
func SetGroup(*exec.Cmd) error { return ErrUnsupported }

// KillGroup reports that Unix process-group cleanup is unavailable on this platform.
func KillGroup(*exec.Cmd) error { return ErrCleanup }
