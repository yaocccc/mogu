package driver

import (
	"context"
	"encoding/json"
)

// ToolReport identifies a live top-level occurrence. Empty or invalid details
// revoke any grant for that call. Historical items are never reports.
type ToolReport struct {
	ToolName   string
	ToolID     string
	Details    json.RawMessage
	Start, End bool
}

// RecordingRequest is constructed from an authorized live tool occurrence,
// not from an RPC method, path or cursor supplied by a remote client.
type RecordingRequest struct {
	Method, ID string
	Version    int
	Incomplete bool
	Error      string
	Cursor     string
	// BeforeRead rechecks permissions immediately before the actual read,
	// including after any asynchronous discovery. It must not be retained.
	BeforeRead func(context.Context) error
}

type RecordingPage struct {
	Records              []json.RawMessage
	Cursor               string
	Reset, More, Partial bool
}

// RecordingReader is a binding-only capability. A cold host must not acquire
// a writer for recording access.
type RecordingReader interface {
	ReadRecording(context.Context, RecordingRequest) (RecordingPage, error)
}
