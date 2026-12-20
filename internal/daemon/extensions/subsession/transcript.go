package subsession

// Ported from pi-goui internal/extensions/worker/transcript.go: the reader of
// optional child recordings. It never knows where the
// backend stores recordings; only the Pi extension bridge does.

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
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

type RPCClient interface {
	CallExtension(context.Context, string, any) (json.RawMessage, error)
}

// Cursor is opaque backend state. The host owns cancellation and polling;
// neither a directory, an offset nor an unvalidated local recording is accepted.
type Cursor struct {
	token   string
	partial bool
}

// Batch is one read: Reset replaces everything read so far.
type Batch struct {
	Reset   bool              `json:"reset"`
	Records []json.RawMessage `json:"records"`
	More    bool              `json:"more"`
}

// ErrInvalid marks malformed descriptors, responses and records.
var ErrInvalid = errors.New("invalid subsession transcript")

type invalidError struct{ msg string }

func (e invalidError) Error() string        { return e.msg }
func (e invalidError) Is(target error) bool { return target == ErrInvalid }

func invalid(msg string) error { return invalidError{msg} }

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
	return c.advance(page.Cursor, page.Partial, Batch{Records: page.Records, Reset: page.Reset, More: page.More})
}

// BridgePage translates a typed owner request to the existing recording
// bridge. The supplied transport enforces BeforeRead at actual dispatch.
func BridgePage(ctx context.Context, client RPCClient, q driver.RecordingRequest) (driver.RecordingPage, error) {
	if !toolview.ValidRecordingMethod(q.Method) || q.Cursor != "" && !ValidID(q.Cursor) || q.BeforeRead == nil {
		return driver.RecordingPage{}, ErrInvalid
	}
	d := Transcript{ID: q.ID, Version: q.Version, Incomplete: q.Incomplete, Error: q.Error}
	next, batch, err := (Cursor{token: q.Cursor}).Read(ctx, client, q.Method, d)
	if err != nil {
		return driver.RecordingPage{}, err
	}
	return driver.RecordingPage{Cursor: next.token, Partial: next.partial, Reset: batch.Reset, More: batch.More, Records: batch.Records}, nil
}

// Read continues the recording using the host-selected method, never a
// field in the descriptor. A zero Cursor starts from the header.
func (c Cursor) Read(ctx context.Context, client RPCClient, method string, d Transcript) (Cursor, Batch, error) {
	var batch Batch
	if !d.Valid() {
		return c, batch, invalid("invalid subsession transcript descriptor")
	}
	if client == nil {
		return c, batch, rpc.ErrExtensionUnavailable
	}
	request := struct {
		Descriptor Transcript `json:"descriptor"`
		Cursor     string     `json:"cursor,omitempty"`
	}{d, c.token}
	raw, err := client.CallExtension(ctx, method, request)
	if err != nil {
		return c, batch, err
	}
	var response struct {
		Batch
		Cursor  string `json:"cursor"`
		Partial bool   `json:"partial"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return c, batch, invalid("invalid subsession transcript response")
	}
	return c.advance(response.Cursor, response.Partial, response.Batch)
}

func (c Cursor) advance(token string, partial bool, batch Batch) (Cursor, Batch, error) {
	if !ValidID(token) {
		return c, Batch{}, invalid("invalid subsession transcript response")
	}
	for _, record := range batch.Records {
		var header struct{ Type string }
		if json.Unmarshal(record, &header) != nil || header.Type == "" {
			return c, Batch{}, invalid("invalid subsession transcript record")
		}
	}
	return Cursor{token: token, partial: partial}, batch, nil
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
	var remote *rpc.ExtensionError
	switch {
	case errors.Is(err, rpc.ErrExtensionUnavailable):
		return ReasonUnsupported
	case errors.Is(err, ErrInvalid):
		return ReasonInvalid
	case errors.As(err, &remote):
		switch remote.Code {
		case "transcript-not-found":
			return ReasonMissing
		case "transcript-permission":
			return ReasonDenied
		case "invalid-transcript":
			return ReasonInvalid
		}
	}
	return ReasonFailed
}
