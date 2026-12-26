package session

import (
	"encoding/json"
	"maps"
	"slices"
)

// LiveBytesAfter checks a suspected overflow without publishing or charging
// the event. Reuse the actual snapshot, delta and tool merge rules on a private
// copy of the live containers. Published record payloads are immutable.
func (s State) LiveBytesAfter(e *LiveEvent) int {
	s.live = slices.Clone(s.live)
	s.aliases = maps.Clone(s.aliases)
	s.tools = maps.Clone(s.tools)
	s.toolIDs = slices.Clip(s.toolIDs)
	s.streamText = nil
	s.init()
	event := e.event
	event.decoded = e.result()
	s.applyEvent(event)
	return s.liveBytes("")
}

// CloseLiveAssistant keeps the admitted partial when its final snapshot is too
// large. Its original start key must not match the next empty message_start.
func (s *State) CloseLiveAssistant() {
	if s.active == "" {
		return
	}
	for i := range s.live {
		r := &s.live[i]
		if r.id == s.active {
			delete(s.aliases, r.key)
			r.key = ""
			break
		}
	}
	s.active, s.streamText = "", nil
	s.project()
}

// NextLiveWindow prepares a smaller, live-only projection for the next event.
// Keep the suffix starting at the active record (even an empty message_start),
// or earlier if the event updates a previous message or its tool. The caller
// owns the old state until it admits the retained bytes and the new event.
// The last result reports whether the event continues an existing record.
func (s *State) NextLiveWindow(e *LiveEvent) (State, int, bool) {
	var snapshot message
	var raw json.RawMessage
	var toolID string
	switch e.Type {
	case "message_start", "message_end", "message_update":
		raw = e.Message
		if e.Type == "message_update" && (len(raw) == 0 || string(raw) == "null") {
			raw, _ = e.AssistantMessageEvent.final()
		}
	default:
		toolID = e.ToolCallID
	}
	var key string
	if len(raw) != 0 && json.Unmarshal(raw, &snapshot) == nil {
		snapshot.userOperation = e.UserOperation
		key = keyOf(snapshot)
	}

	start := len(s.live)
	var replaced string
	continues := false
	for i, r := range s.live {
		if r.id == s.active {
			start = min(start, i)
			continues = e.Type == "message_update" && key == ""
		}
		// Match the first upsert target, including a replayed message_end.
		toolResult := snapshot.Role == "toolResult" && r.msg.Role == "toolResult" &&
			snapshot.ToolCallID != "" && snapshot.ToolCallID == r.msg.ToolCallID
		if key != "" && (r.key == key || snapshot.Role == "assistant" && r.id == s.active || toolResult) {
			start = min(start, i)
			continues = true
			if !toolResult {
				replaced = r.id
			}
			break
		}
	}
	// A bound execution must not become an unnumbered overlay on rollover.
	if toolID != "" {
		for _, item := range s.Items {
			if item.ToolID == toolID && item.MessageIndex > 0 {
				start = min(start, item.MessageIndex-1)
				continues = true
				break
			}
		}
	}

	var next State
	next.Busy, next.serial = s.Busy, s.serial
	next.live = slices.Clone(s.live[start:])
	next.active = s.active
	next.init()
	for _, r := range next.live {
		if r.key != "" {
			next.aliases[r.key] = r.id
		}
	}
	for _, item := range s.Items {
		if item.MessageIndex <= start {
			continue
		}
		if t, ok := s.tools[item.ToolID]; ok {
			next.tools[item.ToolID] = t
			next.toolIDs = append(next.toolIDs, item.ToolID)
		}
	}
	next.project()
	return next, next.liveBytes(replaced), continues
}

func (s *State) liveBytes(replaced string) int {
	used := 0
	for _, r := range s.live {
		// Whole snapshots replace the old payload; tool results may merge.
		if r.id != replaced {
			used += r.msg.liveBytes()
		}
	}
	for _, t := range s.tools {
		used += len(t.ToolID) + len(t.ToolName) + len(t.Text) + len(t.Arguments) + len(t.Details)
	}
	return used
}

// Count retained native payload, including blocks with no visible item.
func (m message) liveBytes() int {
	n := len(m.Role) + len(m.CustomType) + len(m.Content) + len(m.Details) + len(m.Timestamp) + len(m.userOperation) +
		len(m.ToolCallID) + len(m.ToolName) + len(m.ErrorMessage) + len(m.StopReason) +
		len(m.Command) + len(m.Output) + len(m.Summary)
	for _, b := range m.stream {
		n += len(b.Type) + len(b.Text) + len(b.Thinking) + len(b.ID) + len(b.Name) +
			len(b.Arguments) + len(b.Data) + len(b.MimeType)
	}
	return n
}
