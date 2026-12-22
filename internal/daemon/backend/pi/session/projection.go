package session

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/native"
)

// AssistantFailureText returns only fixed messages: native diagnostics may contain credentials.
func AssistantFailureText(diagnostic string) string {
	body := strings.TrimPrefix(diagnostic, "Codex error: ")
	const usage = "You have hit your ChatGPT usage limit"
	switch {
	case strings.HasPrefix(body, "This content was flagged for possible cybersecurity risk."):
		return "The model provider blocked this request for possible cybersecurity risk. If you think this was a mistake, contact the provider."
	case strings.HasPrefix(body, usage+"."), strings.HasPrefix(body, usage+" ("):
		return "You have reached the model provider's usage limit."
	case strings.HasPrefix(body, "Your input exceeds the context window of this model"):
		return "The input exceeds the model's context window."
	case body == "Request timed out.", strings.HasPrefix(body, "Request timed out after "),
		strings.HasPrefix(body, "Codex SSE response headers timed out after "):
		return "The request to the model provider timed out."
	default:
		return "Assistant response failed. The reply may be incomplete."
	}
}

// Cached blocks contain only record-local data. Ordinals and run state are
// applied on every projection; live tool overlays never mutate these blocks.
type projectedBlock struct {
	item               Item
	fields             toolFields
	busy, active, tool bool
}
type recordProjection struct {
	visible bool
	blocks  []projectedBlock
}

func (s *State) runningToolTail(owned []Item) *Item {
	if len(owned) == 0 || len(owned) != len(s.Items) || &owned[0] != s.tailBase ||
		s.tailBase != &s.Items[0] || s.tailBusy != s.Busy {
		return nil
	}
	tail := &owned[len(owned)-1]
	if tail.Role != "tool" || !tail.Running || !s.tools[tail.ToolID].Running || s.stoppedTools[tail.ToolID] {
		return nil
	}
	return tail
}

func (s *State) updateToolTail(tail *Item) ItemChange {
	previous := *tail
	t := s.tools[tail.ToolID]
	if tail.MessageIndex != 0 {
		// Updates never forget live fields. Any still missing must come
		// from the unchanged record, just as in project's overlay pass.
		t = mergeTool(t, toolState{previous, s.tailTool})
		t.MessageIndex = previous.MessageIndex
		t.estimate()
		s.tailTool = t.toolFields
	}
	*tail = t.Item
	last := len(s.Items) - 1
	return ItemChange{Unchanged: s.Items[:last:last], Previous: &previous}
}

// appendTailDelta updates an already-visible final block, including a reply
// following a thinking block in the same assistant message.
func (s *State) appendTailDelta(u assistantUpdate, owned []Item, change *ItemChange) bool {
	if !u.validIndex() || len(s.live) == 0 || len(s.Items) == 0 ||
		s.tailBase != &s.Items[0] || s.tailBusy != s.Busy {
		return false
	}
	r := &s.live[len(s.live)-1]
	p := r.projection
	if r.id != s.active || r.msg.Role != "assistant" || u.ContentIndex != len(r.msg.stream)-1 ||
		p == nil || len(p.blocks) == 0 {
		return false
	}
	last := len(s.Items) - 1
	block, next := r.msg.stream[u.ContentIndex], p.blocks[len(p.blocks)-1]
	if !next.active || s.Items[last].ID != next.item.ID || !s.Items[last].Running ||
		s.Items[last].MessageIndex != s.MessageCount {
		return false
	}
	private := len(owned) == len(s.Items) && &owned[0] == s.tailBase
	// Empty text has no projected item yet. Its first delta needs a full projection.
	switch {
	case u.Type == "text_delta" && block.Type == "text" && block.Text != "":
		block.Text = s.appendDelta(block.Text, u.Delta)
		next.item.Text = block.Text
		change.Text = u.Delta
	case u.Type == "thinking_delta" && block.Type == "thinking":
		block.Thinking = s.appendDelta(block.Thinking, u.Delta)
		next.item.Thinking = block.Thinking
		change.Thinking = u.Delta
	default:
		return false
	}
	r.msg.stream = slices.Clone(r.msg.stream)
	r.msg.stream[u.ContentIndex] = block
	r.projection = &recordProjection{visible: true, blocks: slices.Clone(p.blocks)}
	r.projection.blocks[len(p.blocks)-1] = next
	if !private {
		*change = ItemChange{Unchanged: s.Items[:last:last]}
		s.Items = slices.Clone(s.Items)
		s.tailBase = &s.Items[0]
	}
	s.Items[last].Text, s.Items[last].Thinking = next.item.Text, next.item.Thinking
	return true
}

func (r *record) project() *recordProjection {
	if r.projection != nil {
		return r.projection
	}
	return r.projectBlocks(r.msg.contentBlocks())
}

func (r *record) projectBlocks(parts []content) *recordProjection {
	p := &recordProjection{}
	r.projection = p
	m := r.msg
	if r.summary == "" && (m.Role == "" || (m.Role == "custom" && m.Display != nil && !*m.Display)) {
		return p
	}
	p.visible = true
	// A persisted child occupies a native ordinal but owns no parent blocks.
	if m.ParentToolCallID != "" {
		return p
	}
	add := func(t Item, busy, active bool) {
		if t.Role == "tool" { // Legacy text-only tool message with no arguments.
			t.EstimatedTokens = 1
		}
		p.blocks = append(p.blocks, projectedBlock{item: t, busy: busy, active: active})
	}
	addTool := func(item Item, fields toolFields, busy bool) {
		t := toolState{item, fields}
		t.estimate()
		p.blocks = append(p.blocks, projectedBlock{item: t.Item, fields: t.toolFields, busy: busy, tool: true})
	}
	if r.summary != "" {
		add(Item{ID: r.id, Role: "system", Text: r.summary}, false, false)
		return p
	}
	if m.Role == "user" {
		text, images := userBlocks(parts)
		if text != "" {
			add(Item{ID: r.id + "/0", Role: "user", Text: text, Images: images, Error: m.StopReason == "error"}, false, false)
		}
		return p
	}
	if m.Role == "toolResult" {
		text, chars := toolResultContent(parts)
		addTool(Item{ID: "tool:" + m.ToolCallID, Role: "tool", ToolID: m.ToolCallID, ToolName: m.ToolName, Text: text, Details: m.Details, HasResult: true, Running: m.partial, Error: m.IsError != nil && *m.IsError},
			toolFields{final: !m.partial, resultChars: chars, contentKnown: len(m.Content) > 0, errorKnown: m.IsError != nil}, false)
		return p
	}
	if m.Role == "bashExecution" {
		t := Item{ID: r.id, Role: "tool", ToolID: r.id, ToolName: "bash", Text: m.Output, Details: m.Details, HasResult: true, Error: m.ExitCode != nil && *m.ExitCode != 0}
		if len(t.Details) == 0 && m.ExitCode != nil {
			t.Details, _ = json.Marshal(map[string]int{"exitCode": *m.ExitCode})
		}
		t.Arguments, _ = json.Marshal(map[string]string{"command": m.Command})
		addTool(t, toolFields{final: true, bashExecution: true, contentKnown: true, resultChars: native.UTF16Len(m.Output), errorKnown: m.ExitCode != nil}, false)
		return p
	}
	if m.Role == "compactionSummary" || m.Role == "branchSummary" {
		add(Item{ID: r.id, Role: "system", Text: m.Summary}, false, false)
		return p
	}
	for i, c := range parts {
		id := fmt.Sprintf("%s/%d", r.id, i)
		switch c.Type {
		case "toolCall":
			args := c.Arguments
			if c.Data != "" && c.Name == "write" {
				// A start snapshot may contain {} while deltas carry the live
				// arguments. toolcall_end replaces the block authoritatively.
				if preview := partialWriteArguments(c.Data); len(preview) > 0 {
					args = preview
				}
			} else if (len(args) == 0 || string(args) == "null") && c.Data != "" && json.Valid([]byte(c.Data)) {
				// A delta-only block has no arguments yet; State.Apply (and a JSON
				// round trip) spells that as null. Explicit non-null arguments stay
				// authoritative, and null without accumulated deltas stays null.
				args = json.RawMessage(c.Data)
			}
			addTool(Item{ID: "tool:" + c.ID, Role: "tool", ToolID: c.ID, ToolName: c.Name, Arguments: args}, toolFields{}, true)
		case "thinking":
			add(Item{ID: id, Role: m.Role, Thinking: c.Thinking}, false, true)
		case "text":
			if c.Text != "" {
				add(Item{ID: id, Role: m.Role, Text: c.Text, Error: m.StopReason == "error"}, false, true)
			}
		case "image":
			add(Item{ID: id, Role: m.Role, Text: "[image]"}, false, false)
		}
	}
	// Redact an explicit diagnostic immediately. Without one, keep the
	// partial error marker and wait for message_end before adding a row.
	if m.Role == "assistant" && m.StopReason == "error" && (!m.partial || m.ErrorMessage != "") {
		text := AssistantFailureText(string(m.ErrorMessage))
		add(Item{ID: r.id + "/error", Role: "assistant", Text: text, Error: true}, false, false)
	}
	return p
}
