package driver

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yaocccc/mogu/internal/view"
)

// RecordingReader returns local classifications, never native extension
// errors or messages. An unsupported reader differs from a failed read.
var (
	ErrRecordingUnsupported = errors.New("recording unsupported")
	ErrRecordingMissing     = errors.New("recording not found")
	ErrRecordingDenied      = errors.New("recording permission denied")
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

// RecordingPage carries opaque typed JSON records. The host checks only
// the envelope (a nonempty type), never the backend-specific events.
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

// RecordingProjector is an optional, pure driver capability. It never
// authorizes or reads a recording; only the live binding can do that.
type RecordingProjector interface {
	NewRecordingReplay() RecordingReplay
}

// RecordingReplay prepares a nonempty batch without mutating the receiver
// or previously returned views. A reset must validate a fresh recording.
// The caller commits Next only after a successful, still-authorized read.
type RecordingReplay interface {
	ReplayRecording(records []json.RawMessage, reset bool) (RecordingProjection, error)
}

// RecordingTail shares an immutable prepared update with its replay. No
// native record or prefix copy is needed to bound the published suffix.
type RecordingTail interface {
	Item() view.Item
}

// RecordingProjection contains only the task's own immutable conversation.
// A non-nil Tail replaces the last item; the prefix must be unchanged.
// Terminal facts come from records, not from polling or retry policy.
type RecordingProjection struct {
	Next                      RecordingReplay
	Items                     []view.Item
	Tail                      RecordingTail
	MessageCount              int
	Cwd, Model                string
	Busy, Stopped, Incomplete bool
	Status, Detail            string
}
