// Package procutil provides shared subprocess process-group setup, cleanup,
// and leader-exit observation helpers for backend adapters.
package procutil

import "errors"

var (
	// ErrUnsupported reports that process-group isolation is unavailable on the current platform.
	ErrUnsupported = errors.New("process groups unavailable on this platform")
	// ErrCleanup reports that killing a subprocess process group could not be confirmed.
	ErrCleanup = errors.New("process group cleanup uncertain")
)
