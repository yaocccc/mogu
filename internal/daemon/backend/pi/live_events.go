package pi

import (
	"bytes"
	"cmp"
	"encoding/json"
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
	state         session.State
	working       session.WorkingState
	title         string
	bytes, deltas int
	messageBase   int
	reported      map[string]liveReport
	maxBytes      int
	maxRows       int
}

func (l *liveRun) byteLimit() int {
	if l.maxBytes > 0 {
		return l.maxBytes
	}
	return maxLiveBytes
}

func (l *liveRun) rowLimit() int {
	if l.maxRows > 0 {
		return l.maxRows
	}
	return maxLiveRows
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
	if id == "" || len(id) > 4096 || len(record.Raw) > r.live.byteLimit() {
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
	if retained || len(l.reported) < l.rowLimit() {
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
	maxBytes, maxRows := l.byteLimit(), l.rowLimit()
	n, deltas := len(record.Raw), l.deltas
	if m.Type == "message_update" && (len(m.Message) == 0 || string(m.Message) == "null") {
		u := m.AssistantMessageEvent
		if u.ContentIndex < 0 || u.ContentIndex >= maxRows {
			return false
		}
		switch u.Type {
		case "text_delta", "thinking_delta", "toolcall_delta":
			n = len(u.Delta)
			if n > maxBytes-deltas {
				return false
			}
			deltas += n
		case "text_start", "text_end", "thinking_start", "thinking_end", "toolcall_start", "toolcall_end", "done", "error":
		default:
			return false
		}
	}
	if n > maxBytes {
		return false
	}
	full := max(l.state.MessageCount, len(l.state.Items)) >= maxRows
	total := l.bytes + n
	if !full && total > 2*maxBytes {
		// Repeated progress and whole-message snapshots overwrite payload.
		// Check what would actually remain before discarding the prefix.
		total = l.state.LiveBytesAfter(m)
	}
	if full || total > 2*maxBytes {
		// Local IDs keep their serial across windows. Offset only the
		// completed prefix, never the in-flight message or a replay.
		next, used, continues := l.state.NextLiveWindow(m)
		if used+n > 2*maxBytes || !continues && max(next.MessageCount, len(next.Items)) >= maxRows {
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
	items := l.state.Items
	items = items[max(0, len(items)-l.rowLimit()):]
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
	return &driver.LiveFrame{Items: out, MessageCount: l.messageBase + l.state.MessageCount, Title: l.title, ParentToolID: parent}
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
