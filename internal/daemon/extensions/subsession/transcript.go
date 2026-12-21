package subsession

// Ported from pi-goui internal/extensions/worker/transcript.go: the reader of
// optional child recordings. It never knows where the backend stores them.

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
)

// Transcript is an opaque recording identifier, never a filesystem path.
type Transcript struct {
	Version    int    `json:"version"`
	ID         string `json:"id"`
	Incomplete bool   `json:"incomplete,omitempty"`
	Error      string `json:"error,omitempty"`
}

var transcriptID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func (d Transcript) Valid() bool { return d.Version == 1 && ValidID(d.ID) }

// ValidID reports whether id has the shape of a recording identifier.
func ValidID(id string) bool { return transcriptID.MatchString(id) }

// Cursor is opaque backend state. The host owns cancellation and polling;
// neither a directory, an offset nor an unvalidated local recording is accepted.
type Cursor struct {
	token   string
	partial bool
}

// Batch is one read: Reset replaces everything read so far.
type Batch struct {
	Reset   bool
	Records []json.RawMessage
	More    bool
}

// ErrInvalid marks malformed descriptors, responses and records.
var ErrInvalid = errors.New("invalid subsession transcript")

type invalidError struct{ msg string }

func (e invalidError) Error() string        { return e.msg }
func (e invalidError) Is(target error) bool { return target == ErrInvalid }

// Invalid marks a backend validation error without changing its explanation.
func Invalid(msg string) error { return invalidError{msg} }

func (c Cursor) Partial() bool { return c.partial }

// ReadGranted advances only when a live reader returns a complete, valid
// page. The actor keeps the old cursor on cancellation or invalid replies.
func (c Cursor) ReadGranted(ctx context.Context, r driver.RecordingReader, method string, d Transcript, before func(context.Context) error) (Cursor, Batch, error) {
	if !d.Valid() || !toolview.ValidRecordingMethod(method) || before == nil || r == nil {
		return c, Batch{}, ErrInvalid
	}
	page, err := r.ReadRecording(ctx, driver.RecordingRequest{
		Method: method, ID: d.ID, Version: d.Version, Incomplete: d.Incomplete,
		Error: d.Error, Cursor: c.token, BeforeRead: before,
	})
	if err != nil {
		return c, Batch{}, err
	}
	if err := ValidatePage(page); err != nil {
		return c, Batch{}, err
	}
	return Cursor{token: page.Cursor, partial: page.Partial}, Batch{Records: page.Records, Reset: page.Reset, More: page.More}, nil
}

// ValidatePage checks the cursor and the typed envelope only. Record contents
// and their ordering are the responsibility of the recording projector.
func ValidatePage(page driver.RecordingPage) error {
	if !ValidID(page.Cursor) {
		return Invalid("invalid subsession transcript response")
	}
	for _, record := range page.Records {
		var header struct{ Type string }
		if json.Unmarshal(record, &header) != nil || header.Type == "" {
			return Invalid("invalid subsession transcript record")
		}
	}
	return nil
}

// Reasons a recording cannot be read, for clients to explain in their own
// language. They match the proto.WorkerTranscript* constants.
const (
	ReasonUnsupported = "unsupported"
	ReasonMissing     = "missing"
	ReasonDenied      = "denied"
	ReasonInvalid     = "invalid"
	ReasonFailed      = "failed"
)

// Reason classifies a read error (pi-goui hostui WorkerRecordingErrorReason).
func Reason(err error) string {
	switch {
	case errors.Is(err, driver.ErrRecordingUnsupported):
		return ReasonUnsupported
	case errors.Is(err, ErrInvalid):
		return ReasonInvalid
	case errors.Is(err, driver.ErrRecordingMissing):
		return ReasonMissing
	case errors.Is(err, driver.ErrRecordingDenied):
		return ReasonDenied
	}
	return ReasonFailed
}
