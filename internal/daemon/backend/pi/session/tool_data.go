package session

import (
	"cmp"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

func utf16Length(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}
func jsStringLength(s string) int {
	n := 2
	for _, r := range s {
		switch r {
		case '"', '\\', '\b', '\f', '\n', '\r', '\t':
			n += 2
		default:
			if r < 0x20 {
				n += 6
			} else {
				n += utf16.RuneLen(r)
			}
		}
	}
	return n
}

// JSON.stringify's encoded length, without allocating another copy of large
// content strings or introducing Go's HTML/U+2028 escaping differences.
func jsJSONLength(v any) int {
	switch v := v.(type) {
	case nil:
		return 4
	case string:
		return jsStringLength(v)
	case bool:
		return len(strconv.FormatBool(v))
	case float64:
		if v == 0 {
			return 1
		}
		format := byte('e')
		a := math.Abs(v)
		if a >= 1e-6 && a < 1e21 {
			format = 'f'
		}
		s := strconv.FormatFloat(v, format, -1, 64)
		s = strings.ReplaceAll(s, "e-0", "e-")
		s = strings.ReplaceAll(s, "e+0", "e+")
		return len(s)
	case []any:
		n := 2 + max(0, len(v)-1) // delimiters and commas
		for _, x := range v {
			n += jsJSONLength(x)
		}
		return n
	case map[string]any:
		n := 2 + max(0, len(v)-1)
		for k, x := range v {
			n += jsStringLength(k) + 1 + jsJSONLength(x)
		}
		return n
	}
	return 0
}
func argumentChars(raw json.RawMessage) int {
	if len(raw) == 0 || string(raw) == "null" {
		return 2
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return utf16Length(string(raw))
	}
	return jsJSONLength(v)
}
func toolResultContent(content []content) (string, int) {
	n := 0
	for _, b := range content {
		switch b.Type {
		case "text":
			n += utf16Length(b.Text)
		case "image":
			n += 4800
		}
	}
	return blockText(content), n
}
func (t *toolState) estimate() {
	if !t.argumentCharsKnown {
		if t.bashExecution {
			var args struct{ Command string }
			_ = json.Unmarshal(t.Arguments, &args)
			t.argumentChars = utf16Length(args.Command)
		} else {
			t.argumentChars = argumentChars(t.Arguments)
		}
		t.argumentCharsKnown = true
	}
	if t.bashExecution {
		t.EstimatedTokens = (t.argumentChars + t.resultChars + 3) / 4
		return
	}
	t.EstimatedTokens = (t.argumentChars+3)/4 + (t.resultChars+3)/4
}

// A native result can supersede different values, but not fields mergeTool
// would still take from the execution overlay.
func (t toolState) covers(live toolState) bool {
	return t.final &&
		(t.ToolName != "" || live.ToolName == "") &&
		(len(t.Arguments) != 0 || len(live.Arguments) == 0) &&
		(len(t.Details) != 0 || len(live.Details) == 0) &&
		(t.contentKnown || !live.contentKnown) &&
		(t.errorKnown || !live.errorKnown)
}

// Missing fields in a streaming snapshot do not erase known fields. Explicit
// empty content and details:null are authoritative replacements.
func mergeTool(t, old toolState) toolState {
	t.ToolName = cmp.Or(t.ToolName, old.ToolName)
	if len(t.Arguments) == 0 {
		t.Arguments = old.Arguments
		t.argumentChars = old.argumentChars
		t.argumentCharsKnown = old.argumentCharsKnown
	}
	if len(t.Details) == 0 {
		t.Details = old.Details
	}
	t.HasResult = t.HasResult || old.HasResult
	if !t.contentKnown && old.contentKnown {
		t.contentKnown = true
		t.Text = old.Text
		t.resultChars = old.resultChars
	}
	if !t.errorKnown {
		t.Error = old.Error
		t.errorKnown = old.errorKnown
	}
	return t
}

type toolResult struct {
	Content toolContent
	Details json.RawMessage
	IsError *bool
}

type toolContent struct {
	text  string
	chars int
	known bool
}

// Decode before the input buffer expires instead of retaining a raw copy.
// Even null or unreadable content replaces a previous partial result.
func (c *toolContent) UnmarshalJSON(raw []byte) error {
	c.known = true
	c.text, c.chars = toolResultContent(blocks(raw))
	return nil
}

func (t *toolState) setResult(r toolResult) {
	t.HasResult = true
	if r.Content.known {
		t.contentKnown = true
		t.Text, t.resultChars = r.Content.text, r.Content.chars
	}
	if len(r.Details) > 0 {
		t.Details = r.Details
	}
	if r.IsError != nil {
		t.Error = *r.IsError
		t.errorKnown = true
	}
}
