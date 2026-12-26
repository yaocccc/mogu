package pi

import (
	"encoding/json"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

// RPCEvent describes the effect on actor state of a single native record. The
// transcript and working projections consume records in batches; an
// unrecognized event must not get dropped by this classifier.
type RPCEvent struct {
	UI, RunStarted, RunFailed, Settled bool
	InvalidateStats, RequestStats      bool
	ErrorMessage                       string
	AssistantEnded                     bool
	Outcome                            driver.TurnOutcome
}

// maxToolDetails bounds the Pi tool data decoded for a projected view.
const maxToolDetails = 64 << 10

// rpcAssistantOutcome only recognizes terminal assistant messages. A tool
// request or an unknown stop reason is not a confirmed final reply.
func rpcAssistantOutcome(stop string) driver.TurnOutcome {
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

type rpcEventHeader struct {
	Type, ParentToolCallID string
	Aborted                bool
}

func DecodeEvent(raw json.RawMessage) (RPCEvent, bool) {
	var header rpcEventHeader
	if json.Unmarshal(raw, &header) != nil {
		return RPCEvent{}, false
	}
	return classifyEvent(header, raw), true
}

func DecodeActorEvent(raw json.RawMessage) (RPCEvent, session.ActorRecord, bool) {
	record := session.ActorRecord{Raw: raw}
	var live session.LiveEvent
	if json.Unmarshal(raw, &live) != nil {
		// Malformed transcript fields need not invalidate actor metadata.
		e, ok := DecodeEvent(raw)
		return e, record, ok
	}
	record.Decoded = &live
	header := rpcEventHeader{live.Type, live.ParentToolCallID, live.Aborted}
	return classifyEvent(header, raw), record, true
}

func classifyEvent(header rpcEventHeader, raw json.RawMessage) RPCEvent {
	var e RPCEvent
	switch header.Type {
	case "extension_ui_request":
		e.UI = true
	case "agent_start":
		e.RunStarted = true
		e.InvalidateStats = true
	case "agent_settled":
		e.Settled = true
		e.RunFailed = header.Aborted
		if header.Aborted {
			e.Outcome = driver.TurnInterrupted
		}
		e.InvalidateStats = true
	case "turn_end":
		e.RequestStats = true
	case "compaction_start":
		e.InvalidateStats = true
	case "compaction_end":
		e.InvalidateStats = true
		e.RequestStats = true
	case "message_end":
		var m struct {
			Message struct {
				Role, StopReason, ParentToolCallID string
				ErrorMessage                       json.RawMessage
			}
		}
		if header.ParentToolCallID != "" || json.Unmarshal(raw, &m) != nil || m.Message.ParentToolCallID != "" {
			break
		}
		if m.Message.Role == "assistant" {
			e.AssistantEnded = true
			e.Outcome = rpcAssistantOutcome(m.Message.StopReason)
			switch m.Message.StopReason {
			case "error":
				var diagnostic string
				if json.Unmarshal(m.Message.ErrorMessage, &diagnostic) == nil && diagnostic != "" {
					e.ErrorMessage = session.AssistantFailureText(diagnostic)
				}
				fallthrough
			case "aborted":
				e.RunFailed = true
			}
		}
	}
	return e
}

type rpcStatus struct{ Key, Text string }

type rpcUIUpdate struct {
	Dialog *proto.Dialog
	Status *rpcStatus
	Widget *proto.Widget // nil Lines means delete
	Notice *proto.Notify
	Editor *proto.EditorText
}

// rpcDecodeUI translates native Pi extension UI requests into display
// changes. Membership checks and publication are left to the owning actor.
func rpcDecodeUI(raw json.RawMessage, now time.Time) (out rpcUIUpdate) {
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
		out.Status = &rpcStatus{e.StatusKey, e.StatusText}
	case "setWidget":
		out.Widget = &proto.Widget{Key: e.WidgetKey, Lines: e.WidgetLines, Placement: e.WidgetPlacement}
	case "notify":
		msg := e.Message
		if machineEnvelope.MatchString(msg) {
			return
		}
		if e.NotifyType == "error" {
			msg = "A Pi extension reported an error."
		}
		level := e.NotifyType
		if level != "warning" && level != "error" {
			level = "info"
		}
		out.Notice = &proto.Notify{Level: level, Message: msg}
	case "set_editor_text":
		out.Editor = &proto.EditorText{Text: e.Text}
	}
	return
}
