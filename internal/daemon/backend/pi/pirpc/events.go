package pirpc

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/protocol"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// Event describes the effect on actor state of a single native record. The
// transcript and working projections consume records in batches; an
// unrecognized event must not get dropped by this classifier.
type Event struct {
	UI, RunStarted, RunFailed, Settled, MetadataChanged bool
	InvalidateStats, RequestStats, InvalidateHistory    bool
	ErrorMessage                                        string
	AssistantEnded, RetryStarted                        bool
	Outcome                                             driver.TurnOutcome
	ToolReport                                          *driver.ToolReport
	ToolResultID                                        string // message_end, not a live execution report
}

// MaxToolDetails bounds the Pi tool data decoded for a projected view.
const MaxToolDetails = 64 << 10

// AssistantOutcome only recognizes terminal assistant messages. A tool
// request or an unknown stop reason is not a confirmed final reply.
func AssistantOutcome(stop string) driver.TurnOutcome {
	switch stop {
	case "stop", "length":
		return driver.TurnCompleted
	case "error":
		return driver.TurnFailed
	case "aborted":
		return driver.TurnInterrupted
	}
	return driver.NoTurnEvidence
}

type eventHeader struct {
	Type, ToolName, ParentToolCallID string
	Aborted                          bool
}

func DecodeEvent(raw json.RawMessage) (Event, bool) {
	var header eventHeader
	if json.Unmarshal(raw, &header) != nil {
		return Event{}, false
	}
	return classifyEvent(header, raw, nil), true
}

func DecodeActorEvent(raw json.RawMessage) (Event, session.ActorRecord, bool) {
	record := session.ActorRecord{Raw: raw}
	var live session.LiveEvent
	if json.Unmarshal(raw, &live) != nil {
		// Malformed transcript fields need not invalidate actor metadata.
		e, ok := DecodeEvent(raw)
		return e, record, ok
	}
	record.Decoded = &live
	header := eventHeader{live.Type, live.ToolName, live.ParentToolCallID, live.Aborted}
	return classifyEvent(header, raw, &live), record, true
}

func classifyEvent(header eventHeader, raw json.RawMessage, live *session.LiveEvent) Event {
	var e Event
	// A stats refresh doesn't confirm the recorded branch. Only invalidate
	// it for changes that may affect the history, not metadata or UI events.
	switch header.Type {
	case "agent_start", "agent_settled", "compaction_start", "compaction_end",
		"entry_appended", "message_start", "message_update", "message_end":
		e.InvalidateHistory = true
	case "tool_execution_start", "tool_execution_update", "tool_execution_end":
		e.InvalidateHistory = header.ParentToolCallID == "" // nested calls aren't transcript items
	}
	switch header.Type {
	case "extension_ui_request":
		e.UI = true
	case "agent_start":
		e.RunStarted = true
		e.InvalidateStats = true
	case "auto_retry_start":
		e.RetryStarted = true
	case "agent_settled":
		e.Settled = true
		e.RunFailed = header.Aborted
		if header.Aborted {
			e.Outcome = driver.TurnInterrupted
		}
		e.InvalidateStats = true
	case "tool_execution_start", "tool_execution_update", "tool_execution_end":
		if header.ParentToolCallID != "" {
			break
		}
		r := &driver.ToolReport{ToolName: header.ToolName, Start: header.Type == "tool_execution_start", End: header.Type == "tool_execution_end"}
		// An invalid end must still close the live call and revoke prior
		// grants. Withhold only the report payload, not the display record.
		if r.End {
			if live == nil {
				live = new(session.LiveEvent)
				if json.Unmarshal(raw, live) != nil {
					live.Result = nil
				}
			}
			r.ToolID = live.ToolCallID
			if result := live.Result; result != nil && !live.Aborted &&
				(live.IsError == nil || !*live.IsError) && (result.IsError == nil || !*result.IsError) &&
				(result.ToolCallID == "" || result.ToolCallID == r.ToolID) {
				r.Details = result.Details
			}
		} else if live != nil {
			r.ToolID, r.Details = live.ToolCallID, live.ToolDetails()
		} else {
			var t struct {
				ToolCallID    string
				PartialResult struct{ Details json.RawMessage }
			}
			if json.Unmarshal(raw, &t) == nil {
				r.Details = t.PartialResult.Details
			}
			r.ToolID = t.ToolCallID
		}
		e.ToolReport = r
	case "session_info_changed":
		e.MetadataChanged = true
	case "turn_end":
		e.RequestStats = true
	case "compaction_start":
		e.InvalidateStats = true
	case "compaction_end":
		e.InvalidateStats = true
		e.RequestStats = true
	case "message_end":
		var m struct {
			ToolCallID json.RawMessage
			Message    struct {
				Role, StopReason, ParentToolCallID string
				ErrorMessage, ToolCallID           json.RawMessage
			}
		}
		if header.ParentToolCallID != "" || json.Unmarshal(raw, &m) != nil || m.Message.ParentToolCallID != "" {
			break
		}
		if m.Message.Role == "toolResult" {
			// Match WorkingState's fallback without making assistant outcomes
			// depend on the type of a tool-only field.
			_ = json.Unmarshal(m.Message.ToolCallID, &e.ToolResultID)
			if e.ToolResultID == "" {
				_ = json.Unmarshal(m.ToolCallID, &e.ToolResultID)
			}
		}
		if m.Message.Role == "assistant" {
			e.AssistantEnded = true
			e.Outcome = AssistantOutcome(m.Message.StopReason)
			switch m.Message.StopReason {
			case "error":
				var diagnostic string
				if json.Unmarshal(m.Message.ErrorMessage, &diagnostic) == nil && diagnostic != "" {
					e.ErrorMessage = session.AssistantFailureText
				}
				fallthrough
			case "aborted":
				e.RunFailed = true
			}
		}
	}
	return e
}

type Status struct{ Key, Text string }
type ToolSnapshot struct {
	ToolCallID, ToolName string
	Details              json.RawMessage
}

type UIUpdate struct {
	Snapshot     *ToolSnapshot
	Dialog       *proto.Dialog
	Status       *Status
	Widget       *proto.Widget // nil Lines means delete
	Notice       *proto.Notify
	Editor       *proto.EditorText
	FastSaved    json.RawMessage
	HasFastSaved bool
}

// DecodeUI translates pi-goui compatible extension requests into display
// changes. Membership checks and publication are left to the owning actor.
func DecodeUI(raw json.RawMessage, now time.Time) (out UIUpdate) {
	var e struct {
		ID, Method, Title, Message, Placeholder, Prefill, Text, StatusKey, StatusText, WidgetKey, WidgetPlacement, NotifyType string
		Options, WidgetLines                                                                                                  []string
		Timeout                                                                                                               int
	}
	if json.Unmarshal(raw, &e) != nil {
		return
	}
	switch e.Method {
	case "select", "confirm", "input", "editor":
		if e.ID != "" {
			out.Dialog = &proto.Dialog{ID: e.ID, Method: e.Method, Title: e.Title, Message: e.Message, Placeholder: e.Placeholder, Prefill: e.Prefill, Options: e.Options, Created: now.UnixMilli(), TimeoutMS: e.Timeout, Raw: raw}
		}
	case "setStatus":
		out.Status = &Status{e.StatusKey, e.StatusText}
	case "setWidget":
		out.Widget = &proto.Widget{Key: e.WidgetKey, Lines: e.WidgetLines, Placement: e.WidgetPlacement}
	case "notify":
		msg := e.Message
		if strings.HasPrefix(msg, "pi-ui:rpc:v1:") {
			return
		}
		var code string
		var params *view.NoticeParams
		if ev, ok := protocol.DecodeEvent(msg); ok {
			if ev.Name == "tool.snapshot" {
				var snapshot ToolSnapshot
				if json.Unmarshal(ev.Data, &snapshot) == nil && snapshot.ToolCallID != "" && snapshot.ToolName != "" {
					out.Snapshot = &snapshot
				}
				return
			}
			if ev.Name == "codex.settings-saved" {
				out.FastSaved = ev.Data
				out.HasFastSaved = true
			}
			msg = protocol.Notice(ev)
			if msg == "" {
				return
			}
			if c, p, ok := protocol.Structured(ev); ok {
				code, params = c, &p
			}
		} else if e.NotifyType == "error" {
			msg = "A Pi extension reported an error."
		}
		level := e.NotifyType
		if level != "warning" && level != "error" {
			level = "info"
		}
		out.Notice = &proto.Notify{Level: level, Message: msg, Code: code, Params: params}
	case "set_editor_text":
		out.Editor = &proto.EditorText{Text: e.Text}
	}
	return
}
