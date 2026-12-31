package pi

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/view"
)

const (
	maxLiveBytes = 4 << 20
	maxLiveRows  = 512
)

// Only the translator owns this projection. It has no persisted prefix,
// delivery state or permissions. Working spans the whole run, even when the
// transcript exceeds the display window.
type liveRun struct {
	steers        steerSlots
	state         session.State
	working       session.WorkingState
	title         string
	bytes, deltas int
	messageBase   int
	reported      map[string]liveReport
}

// Pi appends one steering slot before replying "queued", then removes
// one before the corresponding top-level user start. Keep unknown slots
// anonymous: neither queue contents nor user payloads identify a submission.
type steerSlots struct {
	slots         []string
	followUp      int
	added         bool
	next, current string
	primary       string // first user echo of a fresh prompt only
}

// Count the array without allocating or retaining the private strings.
type steerSlot struct{}

func (*steerSlot) UnmarshalJSON(raw []byte) error {
	if len(raw) < 2 || raw[0] != '"' {
		return errors.New("invalid steering slot")
	}
	return nil
}

func (q *steerSlots) update(data []byte) {
	var update struct {
		Steering draftField[[]steerSlot]
		FollowUp draftField[[]steerSlot]
	}
	if len(data) > maxLiveBytes || json.Unmarshal(data, &update) != nil ||
		update.Steering.value == nil || len(update.Steering.value) > maxLiveRows ||
		update.FollowUp.set && (update.FollowUp.value == nil || len(update.FollowUp.value) > maxLiveRows) {
		*q = steerSlots{}
		return
	}
	if update.FollowUp.set {
		q.followUp = len(update.FollowUp.value)
	}
	q.added = false
	n := len(update.Steering.value)
	switch n - len(q.slots) {
	case 1:
		q.slots = append(q.slots, "")
		q.added = true
	case -1:
		q.next, q.slots = q.slots[0], q.slots[1:]
	default:
		// Even an unchanged length may be a replacement, not a follow-up.
		q.slots = make([]string, n)
	}
}

type liveReport struct {
	name    string
	ended   bool
	otherID bool // execution result attributed to an inner call
}

func (r *runEvents) invalidRecord(raw json.RawMessage) (driver.Event, bool) {
	var v struct{ Type, ToolCallID, ParentToolCallID string }
	if r.active && json.Unmarshal(raw, &v) == nil && v.ParentToolCallID == "" && v.ToolCallID != "" {
		switch v.Type {
		case "tool_execution_start", "tool_execution_update", "tool_execution_end":
			return driver.Event{}, false
		}
	}
	return driver.Event{Kind: driver.BindingError, Text: "invalid Pi event"}, true
}

func (r *runEvents) toolOccurrence(record session.ActorRecord) (driver.Event, bool) {
	m := record.Decoded
	id := m.ToolCallID
	if id == "" || len(id) > 4096 || len(record.Raw) > maxLiveBytes {
		return driver.Event{}, false
	}
	start := m.Type == "tool_execution_start"
	end := m.Type == "tool_execution_end"
	l := &r.live
	prior, retained := l.reported[id]
	name := prior.name
	if start {
		name = ""
	} else if prior.ended {
		// Do not project or charge a second result for an already finished execution.
		return driver.Event{}, false
	}
	if m.ToolName == "" && name != "" {
		// Resolve missing names within a live occurrence.
		copy := *m
		copy.ToolName = name
		record.Decoded, m = &copy, &copy
	}
	e, ok := r.displayEvent(record)
	if !ok {
		return driver.Event{}, false
	}
	if end {
		name = ""
	} else if m.ToolName != "" && len(m.ToolName) <= 4096 {
		name = m.ToolName
	}
	if retained || len(l.reported) < maxLiveRows {
		prior.name = name
		prior.ended = end
		prior.otherID = end && m.Result != nil && m.Result.ToolCallID != "" && m.Result.ToolCallID != id
		maputil.Put(&l.reported, id, prior)
	}
	return e, true
}

// Pi can echo an execution result as a transcript message. Keep its
// ordinal but don't charge the same observer input twice.
func (l *liveRun) repeatsToolUsage(m *session.LiveEvent, id string) bool {
	if m.Type != "message_end" || l.working.Extensions == nil {
		return false
	}
	id = cmp.Or(id, m.ToolCallID)
	if prior := l.reported[id]; !prior.ended || prior.otherID {
		return false
	}
	var msg struct {
		ToolName string
		Details  json.RawMessage
	}
	if json.Unmarshal(m.Message, &msg) != nil {
		return false
	}
	name := cmp.Or(msg.ToolName, m.ToolName)
	return slices.ContainsFunc(l.state.Items, func(i view.Item) bool {
		return i.Role == "tool" && i.ToolID == id && (name == "" || name == i.ToolName) &&
			bytes.Equal(i.Details, msg.Details)
	})
}

func (r *runEvents) apply(record session.ActorRecord, e *driver.Event) {
	l := &r.live
	working := &l.working
	if e.Kind == driver.ToolUpdated && l.repeatsToolUsage(record.Decoded, e.ItemID) {
		working = nil
	}
	l.state.ApplyRecord(record, working, time.Now())
	e.State.Working = new(l.working.View())
}

// Charge the private records too, not just the visible text: partial arguments,
// hidden messages and overlays can all retain data. Roll to a new projection
// rather than trimming Items while keeping an unbounded backing history.
func (l *liveRun) admit(record session.ActorRecord) bool {
	m := record.Decoded
	n, deltas := len(record.Raw), l.deltas
	if m.Type == "message_update" && (len(m.Message) == 0 || string(m.Message) == "null") {
		u := m.AssistantMessageEvent
		if u.ContentIndex < 0 || u.ContentIndex >= maxLiveRows {
			return false
		}
		switch u.Type {
		case "text_delta", "thinking_delta", "toolcall_delta":
			n = len(u.Delta)
			if n > maxLiveBytes-deltas {
				return false
			}
			deltas += n
		case "text_start", "text_end", "thinking_start", "thinking_end", "toolcall_start", "toolcall_end", "done", "error":
		default:
			return false
		}
	}
	if n > maxLiveBytes {
		return false
	}
	full := max(l.state.MessageCount, len(l.state.Items)) >= maxLiveRows
	total := l.bytes + n
	if !full && total > 2*maxLiveBytes {
		// Repeated progress and whole-message snapshots overwrite payload.
		// Check what would actually remain before discarding the prefix.
		total = l.state.LiveBytesAfter(m)
	}
	if full || total > 2*maxLiveBytes {
		// Local IDs keep their serial across windows. Offset only the
		// completed prefix, never the in-flight message or a replay.
		next, used, continues := l.state.NextLiveWindow(m)
		if used+n > 2*maxLiveBytes || !continues && max(next.MessageCount, len(next.Items)) >= maxLiveRows {
			return false
		}
		l.messageBase += l.state.MessageCount - next.MessageCount
		l.state, total = next, used+n
	}
	l.bytes, l.deltas = total, deltas
	return true
}

func (l *liveRun) frame(parent string) *driver.LiveFrame {
	// Publish fresh item headers; strings and the session's immutable payloads
	// are shared across frames.
	items, base := l.state.Items, l.messageBase
	if cut := len(items) - maxLiveRows; cut > 0 {
		cut, through := driver.LiveWindowCut(items, cut)
		if cut == len(items) { // A single oversize message still needs a tail.
			cut = len(items) - maxLiveRows
			through = max(0, items[cut].MessageIndex-1)
		}
		base += through
		items = items[cut:]
	}
	out := make([]view.Item, 0, len(items))
	for _, item := range items {
		if item.MessageIndex > 0 {
			item.MessageIndex += l.messageBase
		}
		if len(item.Details) > maxToolDetails {
			item.Details = nil
		}
		if l.title == "" && item.Role == "user" {
			l.title = item.Text
		}
		out = append(out, item)
	}
	return &driver.LiveFrame{Items: out, WindowStart: base + 1, MessageCount: l.messageBase + l.state.MessageCount, Title: l.title, ParentToolID: parent}
}

func (r *runEvents) displayEvent(record session.ActorRecord) (driver.Event, bool) {
	m := record.Decoded
	e := driver.Event{TurnID: r.displayTurn(), State: &driver.StateUpdate{Failed: r.failed}}
	if strings.HasPrefix(m.Type, "tool_execution_") {
		if m.ToolCallID == "" {
			return driver.Event{}, false
		}
		if m.ToolName == "" {
			// A remembered name authorizes usage only, not a transcript row.
			if m.ParentToolCallID != "" || m.Type == "tool_execution_start" || !r.live.working.KnowsToolCall(m.ToolCallID) {
				return driver.Event{}, false
			}
			result := m.PartialResult
			if m.Type == "tool_execution_end" {
				result = m.Result
			}
			if result == nil {
				return driver.Event{}, false
			}
			r.live.working.Apply(record.Raw, time.Now())
			e.State.Working = new(r.live.working.View())
			return driver.Event{Kind: driver.StateUpdated, State: e.State}, true
		}
		e.Kind, e.ItemID = driver.ToolUpdated, m.ToolCallID
		if m.ParentToolCallID == "" {
			e.Display = toolDisplay(m)
		} else if !slices.ContainsFunc(r.live.state.Items, func(i view.Item) bool {
			return i.Role == "tool" && i.ToolID == m.ParentToolCallID
		}) {
			return driver.Event{}, false
		}
		// The session projector ignores nested executions. Their attribution
		// survives, but neither their arguments nor their output leave here.
	} else if m.ParentToolCallID != "" || !r.messageDisplay(m, &e) {
		return driver.Event{}, false
	}
	if m.ParentToolCallID == "" && !r.live.admit(record) {
		if e.Kind == driver.MessageUpdated && e.Display.Finished {
			// A rejected body still ends the stream and reports usage.
			r.live.deltas = 0
			r.live.state.CloseLiveAssistant()
			r.live.working.Apply(record.Raw, time.Now())
		}
		if e.State.Failed {
			e.State.Working = new(r.live.working.View())
			return driver.Event{Kind: driver.StateUpdated, State: e.State}, true
		}
		return driver.Event{}, false
	}
	r.apply(record, &e)
	if e.Kind == driver.MessageUpdated && e.Display.Finished {
		r.live.deltas = 0
	}
	e.Live = r.live.frame(m.ParentToolCallID)
	if e.Kind == driver.UserUpdated {
		e.Live.UserEchoes = r.live.state.LiveUserEchoes()
	}
	if e.Kind == driver.MessageUpdated && !e.Display.Finished {
		// Reuse the projected text instead of retaining a second delta buffer.
		var text []string
		for _, i := range e.Live.Items {
			if i.Role == "assistant" && i.Running && i.Text != "" {
				text = append(text, i.Text)
			}
		}
		e.Text = strings.Join(text, "")
	}
	return e, true
}

func (r *runEvents) messageDisplay(m *session.LiveEvent, e *driver.Event) bool {
	raw := m.Message
	if len(raw) == 0 || string(raw) == "null" {
		if m.Type != "message_update" {
			return false
		}
		u := m.AssistantMessageEvent
		switch u.Type {
		case "done":
			raw = u.Message
		case "error":
			raw = u.Error
			e.State.Failed = true
		default:
			raw = nil
		}
	}
	var msg struct {
		message
		StopReason, ToolCallID string
	}
	if len(raw) > 0 && (json.Unmarshal(raw, &msg) != nil || msg.ParentToolCallID != "" || msg.Role == "") {
		return false
	}
	finished := m.Type == "message_end"
	switch msg.Role {
	case "user":
		m.UserOperation = r.live.steers.current
		e.Kind, e.Text = driver.UserUpdated, visible(msg.message)
	case "toolResult":
		e.Kind, e.ItemID = driver.ToolUpdated, msg.ToolCallID
	case "assistant", "":
		outcome := rpcAssistantOutcome(msg.StopReason)
		e.State.Failed = e.State.Failed || outcome == driver.TurnFailed || outcome == driver.TurnInterrupted
		e.Kind, e.ItemID = driver.MessageUpdated, r.displayItem()
		e.Display = &driver.DisplayUpdate{Finished: finished, Failed: e.State.Failed}
		if finished {
			e.Text = visible(msg.message)
			r.item++
		}
	default:
		return false
	}
	return true
}

func toolDisplay(m *session.LiveEvent) *driver.DisplayUpdate {
	var args struct{ Command string }
	_ = json.Unmarshal(m.Args, &args)
	d := &driver.DisplayUpdate{ToolName: m.ToolName, Command: args.Command, Finished: m.Type == "tool_execution_end", Failed: m.IsError != nil && *m.IsError}
	if result := m.Result; d.Finished && result != nil {
		d.Failed = d.Failed || result.IsError != nil && *result.IsError
		if len(result.Details) <= maxToolDetails {
			d.Details = result.Details
		}
	}
	return d
}
