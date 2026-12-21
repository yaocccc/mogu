// Package child projects Pi child recordings without reading them or
// deciding when another poll is due.
package child

// Ported from pi-goui internal/extensions/worker/replay.go.

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/sessionview"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/extensions/subsession"
)

// Replay and its base are immutable once published. Consecutive streaming
// deltas share the same base; only a general batch detaches its containers.
type Replay struct {
	base *snapshot
	tail *session.PreparedTail
}

type snapshot struct {
	state             session.State
	projection        *sessionview.State
	inheritedMessages int
	visible           []session.Item
}

func (r *Replay) ReplayRecording(records []json.RawMessage, reset bool) (driver.RecordingProjection, error) {
	if reset && !startsWithHeader(records) {
		return driver.RecordingProjection{}, subsession.Invalid("replacement recording does not start with a header")
	}
	if len(records) > 1 {
		records = eventBatch(records)
	}
	if !reset && r.base != nil && len(records) == 1 {
		if tail := r.prepareTail(records[0]); tail != nil {
			next := &Replay{base: r.base, tail: tail}
			return next.project(driver.RecordingProjection{Tail: tail}), nil
		}
	}
	base := &snapshot{}
	if reset || r.base == nil {
		base.projection = &sessionview.State{}
	} else {
		base.state = r.base.state.DetachedWithTail(r.tail)
		base.projection = r.base.projection.Clone()
		base.inheritedMessages = r.base.inheritedMessages
	}
	var out driver.RecordingProjection
	if err := base.replay(records, &out); err != nil {
		return driver.RecordingProjection{}, err
	}
	return (&Replay{base: base}).project(out), nil
}

func (r *Replay) project(out driver.RecordingProjection) driver.RecordingProjection {
	state := &r.base.state
	out.Next, out.Items = r, r.base.visible
	out.Busy, out.Cwd, out.MessageCount = state.Busy, state.Cwd, state.MessageCount
	out.Model = state.Model.ID
	if state.Model.Provider != "" && out.Model != "" {
		out.Model = state.Model.Provider + "/" + out.Model
	}
	return out
}

func startsWithHeader(records []json.RawMessage) bool {
	var first struct{ Type string }
	return len(records) > 0 && json.Unmarshal(records[0], &first) == nil && first.Type == "worker_transcript_header"
}

type replayEvent struct {
	Type, Status, Error, Cwd string
	Complete                 bool
}

func (r *Replay) prepareTail(raw json.RawMessage) *session.PreparedTail {
	var event replayEvent
	if r.base.state.MessageCount <= r.base.inheritedMessages || json.Unmarshal(raw, &event) != nil || event.Type != "message_update" {
		return nil
	}
	return r.base.state.PrepareTailDelta(raw, r.tail)
}

func (r *snapshot) replay(records []json.RawMessage, out *driver.RecordingProjection) error {
	r.state.SetExtensionProjection(r.projection)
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
			return subsession.Invalid(fmt.Sprintf("invalid subsession record: %v", err))
		}
		switch event.Type {
		case "worker_transcript_header":
			flush()
			if err := r.state.LoadEntries(raw); err != nil {
				return subsession.Invalid(fmt.Sprintf("invalid subsession history: %v", err))
			}
			// The fork is projection context, not part of this task's conversation.
			r.inheritedMessages = r.state.MessageCount
			r.state.Cwd = event.Cwd
		case "worker_transcript_end":
			flush()
			out.Status = event.Status
			out.Stopped = true
			r.state.Busy = false
			if !event.Complete || event.Error != "" {
				out.Incomplete, out.Detail = true, event.Error
			}
		default:
			events = append(events, raw)
		}
	}
	flush()
	r.visible = taskItems(r.state.Items, r.inheritedMessages)
	return nil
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
