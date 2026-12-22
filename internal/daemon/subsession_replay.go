package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// childTask is a child row resolved by a tool view declaration.
type childTask struct {
	index   int
	active  bool
	modelID string
	// transcript is nil when the task saved no recording.
	transcript *childTranscript
	// malformed reports a transcript field that is not a valid descriptor.
	malformed bool
}

// recordingTask validates a v1 descriptor from a declared row.
// Only the typed fields, never the raw ref, go to the bridge.
func recordingTask(index int, model string, active bool, ref json.RawMessage) childTask {
	task := childTask{index: index, modelID: model, active: active}
	if len(ref) > 0 && string(ref) != "null" {
		var tr childTranscript
		if json.Unmarshal(ref, &tr) == nil && tr.valid() {
			task.transcript = &tr
		} else {
			task.malformed = true
		}
	}
	return task
}

// childTranscript is an opaque recording identifier, never a filesystem path.
type childTranscript struct {
	Version    int    `json:"version"`
	ID         string `json:"id"`
	Incomplete bool   `json:"incomplete,omitempty"`
	Error      string `json:"error,omitempty"`
}

var transcriptIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func (d childTranscript) valid() bool { return d.Version == 1 && validTranscriptID(d.ID) }

func validTranscriptID(id string) bool { return transcriptIDPattern.MatchString(id) }

// childCursor is opaque backend state. The host owns cancellation and polling;
// neither a directory, an offset nor an unvalidated local recording is accepted.
type childCursor struct {
	token   string
	partial bool
}

var errInvalidTranscript = errors.New("invalid subsession transcript")

type invalidTranscriptError struct{ msg string }

func (e invalidTranscriptError) Error() string        { return e.msg }
func (e invalidTranscriptError) Is(target error) bool { return target == errInvalidTranscript }

// readGranted advances only when a live reader returns a complete, valid page.
// The actor keeps the old cursor on cancellation or invalid replies.
func (c childCursor) readGranted(ctx context.Context, r driver.RecordingReader, method string, d childTranscript, before func(context.Context) error) (childCursor, driver.RecordingPage, error) {
	if !d.valid() || !toolview.ValidRecordingMethod(method) || before == nil || r == nil {
		return c, driver.RecordingPage{}, errInvalidTranscript
	}
	page, err := r.ReadRecording(ctx, driver.RecordingRequest{
		Method: method, ID: d.ID, Version: d.Version, Incomplete: d.Incomplete,
		Error: d.Error, Cursor: c.token, BeforeRead: before,
	})
	if err != nil {
		return c, driver.RecordingPage{}, err
	}
	if err := validateRecordingPage(page); err != nil {
		return c, driver.RecordingPage{}, err
	}
	return childCursor{token: page.Cursor, partial: page.Partial}, page, nil
}

// validateRecordingPage checks the cursor and the typed envelope only.
func validateRecordingPage(page driver.RecordingPage) error {
	if !validTranscriptID(page.Cursor) {
		return invalidTranscriptError{"invalid subsession transcript response"}
	}
	for _, record := range page.Records {
		var header struct{ Type string }
		if json.Unmarshal(record, &header) != nil || header.Type == "" {
			return invalidTranscriptError{"invalid subsession transcript record"}
		}
	}
	return nil
}

// transcriptReason classifies a read error for display by the client.
func transcriptReason(err error) string {
	switch {
	case errors.Is(err, driver.ErrRecordingUnsupported):
		return proto.WorkerTranscriptUnsupported
	case errors.Is(err, errInvalidTranscript):
		return proto.WorkerTranscriptInvalid
	case errors.Is(err, driver.ErrRecordingMissing):
		return proto.WorkerTranscriptMissing
	case errors.Is(err, driver.ErrRecordingDenied):
		return proto.WorkerTranscriptDenied
	}
	return proto.WorkerTranscriptFailed
}

// childReplay owns polling outcomes and the last successfully projected recording.
// Copies can prepare independent reads without mutating the published view.
type childReplayState struct {
	projection     driver.RecordingProjection
	awaitingHeader bool
	status         string
	stopped        bool
	incomplete     bool
	detail         string
	err            error
}

func newChildReplay(decoder driver.RecordingReplay) childReplayState {
	return childReplayState{projection: driver.RecordingProjection{Next: decoder}}
}

type childReplayRead struct {
	page       driver.RecordingPage
	descriptor childTranscript
	err        error
	partial    bool
	taskEnded  bool
}

// apply validates a read transactionally. A malformed replacement keeps the
// previous readable recording and cannot be hidden by a subsequent end record.
func (r *childReplayState) apply(read childReplayRead) bool {
	replacing := read.page.Reset || r.awaitingHeader
	if r.err != nil && r.stopped && !replacing {
		return false
	}
	if read.err != nil {
		r.fail(read.err)
		return true
	}
	recovered := r.err != nil && !r.stopped
	if recovered {
		r.err, r.incomplete, r.detail = nil, false, ""
	}
	wasBusy := r.busy()
	if len(read.page.Records) == 0 {
		r.awaitingHeader = replacing
		r.finish(read)
		return recovered || wasBusy != r.busy()
	}
	if r.projection.Next == nil {
		r.fail(driver.ErrRecordingUnsupported)
		return true
	}
	projected, err := r.projection.Next.ReplayRecording(read.page.Records, replacing)
	if err != nil {
		r.fail(err)
		return true
	}
	if replacing {
		*r = childReplayState{}
	}
	r.projection = projected
	if projected.Stopped {
		r.status, r.stopped = projected.Status, true
	}
	if projected.Incomplete {
		r.incomplete, r.detail = true, projected.Detail
	}
	r.finish(read)
	return true
}

func (r *childReplayState) fail(err error) {
	r.err = err
	r.incomplete, r.detail = true, err.Error()
	if transcriptReason(err) != proto.WorkerTranscriptFailed {
		r.stopped = true
	}
}

func (r *childReplayState) finish(read childReplayRead) {
	if read.descriptor.Incomplete {
		r.incomplete = true
		r.detail = cmp.Or(r.detail, read.descriptor.Error)
		if !read.page.More {
			r.stopped = true
		}
	} else if !r.stopped && read.taskEnded && !read.page.More {
		r.incomplete = true
		r.detail = cmp.Or(r.detail, "task ended without a terminal record")
		r.stopped = true
	}
	if r.stopped && read.partial {
		r.incomplete = true
		r.detail = cmp.Or(r.detail, "incomplete trailing record")
	}
}

func (r *childReplayState) itemParts() ([]view.Item, driver.RecordingTail) {
	return r.projection.Items, r.projection.Tail
}

func (r *childReplayState) view() driver.RecordingProjection {
	v := r.projection
	v.Next = nil
	v.Busy, v.Stopped, v.Status = r.busy(), r.stopped, r.status
	v.Incomplete, v.Detail = r.incomplete, r.detail
	if v.Tail != nil {
		v.Items = slices.Clone(v.Items)
		v.Items[len(v.Items)-1] = v.Tail.Item()
		v.Tail = nil
	}
	return v
}

func (r *childReplayState) tailOnly() bool { return r.projection.Tail != nil }
func (r *childReplayState) busy() bool     { return r.projection.Busy && !r.stopped }
func (r *childReplayState) model() string  { return r.projection.Model }
