package worker

// Ported from pi-goui internal/extensions/worker/transcript.go: the reader of
// the optional Worker extension's task recordings. It never knows where the
// backend stores recordings; only the Pi extension bridge does.

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"

	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
)

// Transcript is an opaque recording identifier, never a filesystem path. It
// is the details.tasks[].transcript object of a Worker tool item.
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
var ErrInvalid = errors.New("invalid Worker transcript")

type invalidError struct{ msg string }

func (e invalidError) Error() string        { return e.msg }
func (e invalidError) Is(target error) bool { return target == ErrInvalid }

func invalid(msg string) error { return invalidError{msg} }

func (c Cursor) Partial() bool { return c.partial }

// Read continues the recording from c. A zero Cursor starts from the header.
func (c Cursor) Read(ctx context.Context, client RPCClient, d Transcript) (Cursor, Batch, error) {
	var batch Batch
	if !d.Valid() {
		return c, batch, invalid("invalid Worker transcript descriptor")
	}
	if client == nil {
		return c, batch, rpc.ErrExtensionUnavailable
	}
	request := struct {
		Descriptor Transcript `json:"descriptor"`
		Cursor     string     `json:"cursor,omitempty"`
	}{d, c.token}
	raw, err := client.CallExtension(ctx, "worker.transcript", request)
	if err != nil {
		return c, batch, err
	}
	var response struct {
		Batch
		Cursor  string `json:"cursor"`
		Partial bool   `json:"partial"`
	}
	if err := json.Unmarshal(raw, &response); err != nil || !transcriptID.MatchString(response.Cursor) {
		return c, batch, invalid("invalid Worker transcript response")
	}
	for _, record := range response.Records {
		var header struct{ Type string }
		if json.Unmarshal(record, &header) != nil || header.Type == "" {
			return c, batch, invalid("invalid Worker transcript record")
		}
	}
	return Cursor{token: response.Cursor, partial: response.Partial}, response.Batch, nil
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
