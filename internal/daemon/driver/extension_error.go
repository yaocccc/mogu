package driver

import "errors"

// RecordingReader returns local classifications, never native extension
// errors or messages. An unsupported reader differs from a failed read.
var (
	ErrRecordingUnsupported = errors.New("recording unsupported")
	ErrRecordingMissing     = errors.New("recording not found")
	ErrRecordingDenied      = errors.New("recording permission denied")
)
