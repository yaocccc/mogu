// Package preview reads and validates bounded file previews. The caller
// authorizes the session; cwd is a base for relative paths, not a sandbox.
package preview

import "errors"

// Result contains the cwd-relative display path and standard base64 data.
type Result struct {
	Path     string
	MIMEType string
	Data     string
}

var (
	ErrNotFound    = errors.New("preview not found")
	ErrUnsupported = errors.New("unsupported preview")
	ErrTooLarge    = errors.New("preview too large")
)
