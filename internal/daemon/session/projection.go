package session

import (
	"encoding/json"
	"fmt"
)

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
		add(Item{ID: r.id, Role: "system", Text: r.summary, Compaction: r.compaction}, false, false)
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
		addTool(t, toolFields{final: true, bashExecution: true, contentKnown: true, resultChars: utf16Length(m.Output), errorKnown: m.ExitCode != nil}, false)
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
	if m.ErrorMessage != "" {
		add(Item{ID: r.id + "/error", Role: "assistant", Text: m.ErrorMessage, Error: true}, false, false)
	}
	return p
}
