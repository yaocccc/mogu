package pi

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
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
}

func (r *runEvents) apply(record session.ActorRecord, e *driver.Event) {
	l := &r.live
	working := &l.working
	if _, registered := r.background[e.ItemID]; registered && e.Kind == driver.ToolUpdated && e.Display == nil {
		// A replayed toolResult still contributes its message ordinal, but
		// its receipt must not roll the observer back after a snapshot.
		working = nil
	}
	l.state.ApplyActorRecords([]session.ActorRecord{record}, working, time.Now(), l.state.Items)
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
	if l.bytes+n > 2*maxLiveBytes || l.state.MessageCount >= maxLiveRows || len(l.state.Items) >= maxLiveRows {
		// Local IDs keep their serial across windows. Offset only the
		// completed prefix, never the in-flight message or a replay.
		next, used, continues := l.state.NextLiveWindow(m)
		if used+n > 2*maxLiveBytes || !continues && max(next.MessageCount, len(next.Items)) >= maxLiveRows {
			return false
		}
		l.messageBase += l.state.MessageCount - next.MessageCount
		l.state, l.bytes = next, used
	}
	l.deltas = deltas
	l.bytes += n
	return true
}

func (l *liveRun) frame(parent string) *driver.LiveFrame {
	// ApplyActorRecords can reuse its private tail. Publish fresh item headers;
	// strings and the session's immutable payloads are shared across frames.
	items := l.state.Items
	items = items[max(0, len(items)-maxLiveRows):]
	out := make([]view.Item, 0, len(items))
	for _, item := range items {
		// The session projection adds errorMessage as a separate diagnostic.
		// Filter it on every snapshot, not the legitimate failed reply blocks.
		if item.Role == "assistant" && strings.HasSuffix(item.ID, "/error") {
			continue
		}
		if item.MessageIndex > 0 {
			item.MessageIndex += l.messageBase
		}
		if len(item.Details) > pirpc.MaxToolDetails {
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
			// A remembered name authorizes usage only, not a transcript row or receipt.
			if m.ParentToolCallID != "" || m.Type == "tool_execution_start" || !r.live.working.KnowsToolCall(m.ToolCallID) {
				return driver.Event{}, false
			}
			result := m.PartialResult
			if m.Type == "tool_execution_end" {
				result = m.Result
			}
			if _, registered := r.background[m.ToolCallID]; registered || result == nil {
				return driver.Event{}, false
			}
			if _, registered := r.background[result.ToolCallID]; registered {
				return driver.Event{}, false
			}
			r.live.working.Apply(record.Raw, time.Now())
			e.State.Working = new(r.live.working.View())
			return driver.Event{Kind: driver.StateUpdated, State: e.State}, true
		}
		e.Kind, e.ItemID = driver.ToolUpdated, m.ToolCallID
		if m.ParentToolCallID == "" {
			if m.Type == "tool_execution_start" {
				delete(r.background, m.ToolCallID)
			} else if _, ok := r.background[m.ToolCallID]; ok {
				// After a receipt only versioned snapshots can advance this call.
				return driver.Event{}, false
			}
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
	if e.Kind == driver.ToolUpdated && e.Display != nil && e.Display.Finished && !e.Display.Failed &&
		!m.Aborted && m.Result != nil && (m.Result.ToolCallID == "" || m.Result.ToolCallID == e.ItemID) {
		r.registerBackground(&e)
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
		StopReason, ToolCallID, ParentToolCallID string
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
		outcome := pirpc.AssistantOutcome(msg.StopReason)
		e.State.Failed = e.State.Failed || outcome == driver.TurnFailed || outcome == driver.TurnInterrupted
		e.Kind, e.ItemID = driver.MessageUpdated, r.displayItem()
		e.Display = &driver.DisplayUpdate{Finished: finished, Failed: e.State.Failed}
		if finished {
			// A nested done/error update can signal a display failure, but
			// only the native assistant message_end supplies terminal evidence.
			r.outcome, r.failed = outcome, e.State.Failed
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
		if len(result.Details) <= pirpc.MaxToolDetails {
			d.Details = result.Details
		}
	}
	return d
}
