// Package native projects recorded Pi transcripts without a running backend.
package native

import (
	"bytes"
	"encoding/json"
	"slices"
	"unicode/utf16"

	"github.com/yaocccc/mogu/internal/daemon/driver/contextdata"
)

// Fields are optional entry-level data, discarded after snapshot preparation.
// Decoding a malformed checkpoint or edit must never fail a history load.
type Fields struct {
	SystemMessage    json.RawMessage `json:"systemMessage,omitempty"`
	FirstKeptEntryID json.RawMessage `json:"firstKeptEntryId,omitempty"`
	TargetID         json.RawMessage `json:"targetId,omitempty"`
	Replacement      json.RawMessage `json:"replacement,omitempty"`
	Content          json.RawMessage `json:"content,omitempty"`
}

// Entry borrows the authenticated branch's data for the duration of ReplayPrefix.
type Entry struct {
	Fields
	ID, Type, Role, Summary string
	Message                 json.RawMessage
	Counts                  Counts
}

// Block is the native message content shape shared with history projection.
type Block struct {
	Type, Text, Thinking, ID, Name string
	Arguments                      json.RawMessage
	Data, MimeType                 string
}

// Counts can be cached alongside a decoded message without keeping its blocks.
type Counts struct {
	body, thinking, calls int
	partial               bool
}

// UTF16Len counts UTF-16 code units, matching JavaScript's String.length.
func UTF16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func tokens(n int) int { return (n + 3) / 4 }

// Measure uses Pi's character heuristic, separating calls from declarations.
func Measure(parts []Block, err error) Counts {
	c := Counts{partial: err != nil}
	for i := range parts {
		c.add(&parts[i])
	}
	return c
}

func (c *Counts) add(b *Block) {
	switch b.Type {
	case "text":
		c.body += UTF16Len(b.Text)
	case "image":
		c.body += 4800
	case "thinking":
		c.thinking += UTF16Len(b.Thinking)
	case "toolCall":
		c.calls += UTF16Len(b.Name) + UTF16Len(string(b.Arguments))
		c.partial = c.partial || b.Name == "" || len(b.Arguments) == 0
	default:
		c.partial = true
	}
}

// Only checkpoints, custom entries and edits lack cached content counts.
func content(raw json.RawMessage) Counts {
	if len(raw) > 0 && raw[0] == '"' {
		var s string
		err := json.Unmarshal(raw, &s)
		return Counts{body: UTF16Len(s), partial: err != nil}
	}
	// Stream optional arrays: even a small malformed edit can contain
	// millions of empty elements. Never allocate a Block slice for them.
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return Counts{partial: true}
	}
	var c Counts
	for i := 0; d.More(); i++ {
		var b Block
		if i >= 8192 || d.Decode(&b) != nil {
			return Counts{partial: true}
		}
		c.add(&b)
	}
	return c
}

// The last compaction replaces the prefix. A missing boundary cannot
// authorize replay of anything preceding that checkpoint.
func retained(path []Entry) (start, checkpoint int, partial bool) {
	for i, e := range slices.Backward(path) {
		if e.Type == "compaction" {
			var kept string
			if json.Unmarshal(e.FirstKeptEntryID, &kept) == nil && kept != "" {
				for j := range path[:i+1] {
					if path[j].ID == kept {
						return j, i, false
					}
				}
			}
			return i, i, true
		}
	}
	return 0, -1, false
}

// ReplayPrefix reads a bounded, validated root-to-leaf path. Apply the last
// valid edit to each message's counts, never to the cached projection or
// transcript. It distinguishes an authenticated path with no effective system
// declaration (nil, true) from a failed replay. Only this replay knows which
// declarations survived the last compaction.
func ReplayPrefix(path []Entry) (*contextdata.ContextBreakdown, bool) {
	out := &breakdown{}
	out.Categories = make(map[string]int)
	start, checkpoint, partial := retained(path)
	out.Partial = partial
	edits := make(map[string]Counts)
	for _, e := range path[start:] {
		if e.Type != "context_edit" {
			continue
		}
		var id string
		if json.Unmarshal(e.TargetID, &id) != nil || id == "" {
			out.Partial = true
			continue
		}
		if string(e.Replacement) == "null" {
			edits[id] = Counts{}
			continue
		}
		var edit struct{ Content json.RawMessage }
		if json.Unmarshal(e.Replacement, &edit) != nil {
			out.Partial = true
			continue
		}
		if counts := content(edit.Content); !counts.partial {
			edits[id] = counts
		} else {
			out.Partial = true
		}
	}

	var prompt system
	for i := start; i < len(path); i++ {
		e := path[i]
		replacement, edited := edits[e.ID]
		switch e.Type {
		case "compaction":
			if i != checkpoint {
				continue
			}
			if edited || (len(e.SystemMessage) != 0 && !prompt.apply(e.SystemMessage)) {
				return nil, false
			}
			out.add("compacted", UTF16Len(e.Summary))
		case "branch_summary":
			out.add("compacted", UTF16Len(e.Summary))
		case "message", "custom_message":
			if e.Type == "custom_message" {
				e.Role, e.Counts = "custom", content(e.Content)
			}
			if e.Role == "system" {
				// Even retained system messages are folded into the checkpoint.
				if i > checkpoint && (edited || !prompt.apply(e.Message)) {
					return nil, false
				}
				continue
			}
			if edited {
				switch e.Role {
				case "user", "assistant", "toolResult", "custom":
					e.Counts = replacement
					delete(edits, e.ID)
				}
			}
			out.message(e)
		}
	}
	out.Partial = out.Partial || len(edits) != 0
	if !prompt.seen {
		return nil, !out.Partial
	}
	prompt.finish(out)
	return &out.ContextBreakdown, true
}

type breakdown struct{ contextdata.ContextBreakdown }

func (d *breakdown) add(category string, n int) {
	if n > 0 {
		d.Categories[category] += tokens(n)
	}
}

func (d *breakdown) message(e Entry) {
	c := e.Counts
	switch e.Role {
	case "user", "assistant":
		d.add(e.Role, c.body)
	case "toolResult":
		d.add("output", c.body)
	case "custom":
		d.add("extensions", c.body)
	case "bashExecution":
		var bash struct {
			Command, Output    string
			ExcludeFromContext bool
		}
		if json.Unmarshal(e.Message, &bash) != nil {
			d.Partial = true
		} else if !bash.ExcludeFromContext {
			d.add("other", UTF16Len(bash.Command)+UTF16Len(bash.Output))
		}
		return
	case "branchSummary", "compactionSummary":
		d.add("compacted", UTF16Len(e.Summary))
		return
	default:
		d.add("other", c.body)
		d.Partial = true
	}
	d.add("thinking", c.thinking)
	d.add("calls", c.calls)
	d.Partial = d.Partial || c.partial
}
