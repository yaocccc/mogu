package subsession

// Ported from pi-goui internal/extensions/worker/replay.go. Mogu reports
// facts (Incomplete, Detail, Status) instead of display strings, so every
// client can explain them in its own language.

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"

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
	visible           []session.Item
	tail              *session.PreparedTail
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
	// A malformed recording needs a validated reset. A transport error
	// leaves the last valid cursor and recording available for another read.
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

// Apply validates a read transactionally. A malformed replacement keeps the
// previous readable recording and cannot be hidden by a subsequent end record.
// A single streaming update can replace just the final record and item.
// Other batches detach the mutable containers before replay.
func (r *Replay) Apply(read ReplayRead) bool {
	replacing := read.Batch.Reset || r.awaitingHeader
	if r.Err != nil && r.Stopped && !replacing {
		return false
	}
	if read.Err != nil {
		r.fail(read.Err)
		return true
	}
	recovered := r.Err != nil && !r.Stopped
	if recovered {
		r.Err, r.Incomplete, r.Detail = nil, false, ""
	}
	wasBusy := r.state.Busy
	if len(read.Batch.Records) == 0 {
		r.awaitingHeader = replacing
		r.bindProjection()
		r.finish(read)
		return recovered || wasBusy != r.state.Busy
	}
	records := read.Batch.Records
	if len(records) > 1 {
		records = eventBatch(records)
	}
	var next Replay
	if replacing {
		if !startsWithHeader(read.Batch.Records) {
			r.fail(invalid("replacement recording does not start with a header"))
			return true
		}
	} else {
		if len(records) == 1 && r.applyTail(records[0]) {
			r.finish(read)
			return true
		}
		// Only a successful replay needs to filter the task's visible items.
		next = *r
		next.state = r.state.DetachedWithTail(r.tail)
		next.tail = nil
		next.projection = r.projection.Clone()
		next.initialized = false
	}
	if err := next.replay(records); err != nil {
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
	if Reason(err) != ReasonFailed {
		r.Stopped, r.state.Busy = true, false
	}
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

type replayEvent struct {
	Type, Status, Error, Cwd string
	Complete                 bool
}

func (r *Replay) applyTail(raw json.RawMessage) bool {
	var event replayEvent
	if r.state.MessageCount <= r.inheritedMessages || json.Unmarshal(raw, &event) != nil || event.Type != "message_update" {
		return false
	}
	tail := r.state.PrepareTailDelta(raw, r.tail)
	if tail == nil {
		return false
	}
	r.tail = tail
	return true
}

func (r *Replay) replay(records []json.RawMessage) error {
	r.bindProjection()
	var events []json.RawMessage
	flush := func() {
		if len(events) > 0 {
			r.state.ApplyBatch(events)
			events = nil
		}
	}
	for _, raw := range records {
		var event replayEvent
		if err := json.Unmarshal(raw, &event); err != nil {
			return invalid(fmt.Sprintf("invalid subsession record: %v", err))
		}
		switch event.Type {
		case "worker_transcript_header":
			flush()
			if err := r.state.LoadEntries(raw); err != nil {
				return invalid(fmt.Sprintf("invalid subsession history: %v", err))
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
	r.visible = taskItems(r.state.Items, r.inheritedMessages)
	return nil
}

func (r *Replay) finish(read ReplayRead) {
	if read.Descriptor.Incomplete {
		r.Incomplete = true
		r.Detail = cmp.Or(r.Detail, read.Descriptor.Error)
		if !read.Batch.More {
			r.Stopped, r.state.Busy = true, false
		}
	} else if !r.Stopped && read.TaskEnded && !read.Batch.More {
		r.Incomplete = true
		r.Detail = cmp.Or(r.Detail, "task ended without a terminal record")
		r.Stopped, r.state.Busy = true, false
	}
	if r.Stopped && read.Partial {
		r.Incomplete = true
		r.Detail = cmp.Or(r.Detail, "incomplete trailing record")
	}
}

// ItemParts lets a bounded reader trim the immutable base before copying
// the retained suffix. A non-nil tail replaces the last item of the base.
func (r *Replay) ItemParts() ([]session.Item, *session.PreparedTail) {
	return r.visible, r.tail
}

// View is a read-only projection of the task's own conversation. The inherited
// branch remains in the replay state for message/tool attribution, but is never
// exposed as task output. As with session.State, callers must not mutate its items.
func (r *Replay) View() session.State {
	view := r.state
	view.Items = r.visible
	if r.tail != nil {
		view.Items = slices.Clone(view.Items)
		view.Items[len(view.Items)-1] = r.tail.Item()
	}
	return view
}

// Live tools can lack an ordinal, or acquire a child ordinal in an inherited
// tool slot. Only the latter needs a filtered copy instead of a shared suffix.
func taskItems(items []session.Item, inherited int) []session.Item {
	hidden := func(it session.Item) bool {
		return it.MessageIndex <= inherited && (it.MessageIndex != 0 || it.Role != "tool")
	}
	for len(items) != 0 && hidden(items[0]) {
		items = items[1:]
	}
	if len(items) == 0 {
		return nil
	}
	if slices.ContainsFunc(items, hidden) {
		return slices.DeleteFunc(slices.Clone(items), hidden)
	}
	return items[:len(items):len(items)]
}

// TailOnly reports whether the last successful nonempty read could only
// have changed text or thinking on the final item.
func (r *Replay) TailOnly() bool { return r.tail != nil }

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
