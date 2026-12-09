package worker

// Ported from pi-goui internal/extensions/worker/replay.go. Mogu reports
// facts (Incomplete, Detail, Status) instead of display strings, so every
// client can explain them in its own language.

import (
	"encoding/json"
	"fmt"

	"github.com/yaocccc/mogu/internal/daemon/extensions/sessionview"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// Replay owns the recording protocol and its session projection. Its zero
// value is ready to read; callers only schedule reads and use View().
type Replay struct {
	initialized       bool
	projection        *sessionview.State
	state             session.State
	inheritedMessages int
	// awaitingHeader records a reset whose replacement header has not arrived
	// (an empty or half-written first line). The readable recording is kept
	// until the replacement starts with a validated header.
	awaitingHeader bool
	// Status is the terminal status of the end record; Stopped is set once no
	// further records are expected.
	Status  string
	Stopped bool
	// Incomplete reports a recording that ended without a complete terminal
	// record, or whose reading failed; Detail is the backend's explanation.
	Incomplete bool
	Detail     string
	// Err is sticky until a validated reset. A later end record cannot hide it.
	Err error
}

// ReplayRead contains facts from a read and the caller's polling policy.
// TaskEnded means the caller's grace period for a terminal record has elapsed.
type ReplayRead struct {
	Batch      Batch
	Descriptor Transcript
	Err        error
	Partial    bool
	TaskEnded  bool
}

// Detached is captured on the owning goroutine. Both the native state and its
// optional projection get independent mutable containers; replaying this copy
// never changes the currently displayed recording.
func (r *Replay) Detached() Replay {
	next := *r
	next.state = r.state.Detached()
	next.projection = r.projection.Clone()
	next.initialized = false
	return next
}

// Apply validates a read transactionally. A malformed replacement keeps the
// previous readable recording and cannot be hidden by a subsequent end record.
// Hosts run nonempty reads on a detached background owner.
func (r *Replay) Apply(read ReplayRead) bool {
	replacing := read.Batch.Reset || r.awaitingHeader
	if r.Err != nil && !replacing {
		return false
	}
	if read.Err != nil {
		r.fail(read.Err)
		return true
	}
	wasBusy := r.state.Busy
	if len(read.Batch.Records) == 0 {
		r.awaitingHeader = replacing
		r.bindProjection()
		r.finish(read)
		return wasBusy != r.state.Busy
	}
	next := r.Detached()
	if replacing {
		if !startsWithHeader(read.Batch.Records) {
			r.fail(invalid("replacement recording does not start with a header"))
			return true
		}
		next = Replay{}
	}
	if err := next.replay(read.Batch); err != nil {
		r.fail(err)
		return true
	}
	next.finish(read)
	*r = next
	return true
}

func (r *Replay) fail(err error) {
	r.Err = err
	r.Incomplete, r.Detail = true, err.Error()
	r.Stopped, r.state.Busy = true, false
}

func startsWithHeader(records []json.RawMessage) bool {
	var first struct{ Type string }
	return json.Unmarshal(records[0], &first) == nil && first.Type == "worker_transcript_header"
}

func (r *Replay) bindProjection() {
	if !r.initialized {
		if r.projection == nil {
			r.projection = &sessionview.State{}
		}
		r.state.SetExtensionProjection(r.projection)
		r.initialized = true
	}
}

func (r *Replay) replay(batch Batch) error {
	r.bindProjection()
	var events []json.RawMessage
	flush := func() {
		if len(events) > 0 {
			r.state.ApplyBatch(events)
			events = nil
		}
	}
	for _, raw := range eventBatch(batch.Records) {
		var event struct {
			Type, Status, Error, Cwd string
			Complete                 bool
		}
		if err := json.Unmarshal(raw, &event); err != nil {
			return invalid(fmt.Sprintf("invalid Worker record: %v", err))
		}
		switch event.Type {
		case "worker_transcript_header":
			flush()
			if err := r.state.LoadEntries(raw); err != nil {
				return invalid(fmt.Sprintf("invalid Worker history: %v", err))
			}
			// The fork is projection context, not part of this task's conversation.
			r.inheritedMessages = r.state.MessageCount
			r.state.Cwd = event.Cwd
		case "worker_transcript_end":
			flush()
			r.Status = event.Status
			r.Stopped = true
			r.state.Busy = false
			if !event.Complete || event.Error != "" {
				r.Incomplete, r.Detail = true, event.Error
			}
		default:
			events = append(events, raw)
		}
	}
	flush()
	return nil
}

func (r *Replay) finish(read ReplayRead) {
	if read.Descriptor.Incomplete {
		r.Incomplete = true
		if r.Detail == "" {
			r.Detail = read.Descriptor.Error
		}
		if !read.Batch.More {
			r.Stopped = true
			r.state.Busy = false
		}
	}
	if !r.Stopped && read.TaskEnded && !read.Batch.More {
		r.Incomplete = true
		if r.Detail == "" {
			r.Detail = "task ended without a terminal record"
		}
		r.Stopped = true
		r.state.Busy = false
	}
	if r.Stopped && read.Partial {
		r.Incomplete = true
		if r.Detail == "" {
			r.Detail = "incomplete trailing record"
		}
	}
}

// View is a read-only projection of the task's own conversation. The inherited
// branch remains in the replay state for message/tool attribution, but is never
// exposed as task output. As with session.State, callers must not mutate its items.
func (r *Replay) View() session.State {
	view := r.state
	view.Items = nil
	for _, item := range r.state.Items {
		// Live tools acquire their ordinal when the assistant snapshot arrives;
		// persisted tools in the inherited branch already have an ordinal.
		unattributed := item.MessageIndex == 0 && item.Role == "tool"
		if item.MessageIndex > r.inheritedMessages || unattributed {
			view.Items = append(view.Items, item)
		}
	}
	return view
}

// Busy reports a task still producing records.
func (r *Replay) Busy() bool { return r.state.Busy && !r.Stopped }

// Model is the recording's model identifier, when its history names one.
func (r *Replay) Model() string {
	m := r.state.Model
	if m.Provider != "" && m.ID != "" {
		return m.Provider + "/" + m.ID
	}
	return m.ID
}
