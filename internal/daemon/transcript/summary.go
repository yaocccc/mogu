// Package transcript projects immutable view items for display within a JSON byte budget.
package transcript

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/yaocccc/mogu/internal/view"
)

// CanSummarize excludes running tools, whose output is still changing.
func CanSummarize(v view.Item) bool {
	return !v.Running && (v.Role == "tool" || v.Role == "toolResult")
}

// Only inspect a bounded prefix. In particular, a path before a multi-MB diff
// is useful even though the rest of the argument cannot be decoded here.
func toolHint(args json.RawMessage) string {
	if len(args) == 0 {
		return ""
	}
	prefix := args[:min(len(args), 4096)]
	d := json.NewDecoder(bytes.NewReader(prefix))
	token, _ := d.Token()
	if token == json.Delim('[') { // File changes: [{path, diff}, ...]
		token, _ = d.Token()
	}
	if token != json.Delim('{') {
		return ""
	}
	var fallback string
	for d.More() {
		k, _ := d.Token()
		key, ok := k.(string)
		if !ok {
			break
		}
		if fallback == "" {
			fallback = Prefix(key, 64) + ": …"
		}
		offset := d.InputOffset()
		var value any
		err := d.Decode(&value)
		switch key {
		case "command", "path", "file_path", "filePath", "file", "pattern", "query", "url", "name", "title", "description":
			s, _ := value.(string)
			if err != nil && len(args) > len(prefix) {
				// Even the first command may exceed the lookahead limit.
				if raw := bytes.TrimLeft(prefix[offset:], ": \r\t\n"); len(raw) > 1 && raw[0] == '"' {
					s = string(raw[1:])
				}
			}
			if hint := strings.Join(strings.Fields(Prefix(s, 160)), " "); hint != "" {
				return hint
			}
		}
		if err != nil {
			break
		}
	}
	return fallback
}

// ToolSummary returns a lazy tool card and its encoded size, excluding array brackets.
func ToolSummary(v view.Item, budget int) (view.Item, int) {
	s := view.Item{
		Source: v.Source,
		ID:     v.ID, Role: v.Role, ToolID: v.ToolID, ToolName: v.ToolName,
		MessageIndex: v.MessageIndex, EstimatedTokens: v.EstimatedTokens,
		HasResult: v.HasResult, Error: v.Error, ToolSummary: true, Display: v.Display,
		ToolHint: toolHint(v.Arguments), Text: Prefix(v.Text, 256),
	}
	// JSON escaping can expand even a short preview past the smallest page.
	// Never turn a summary into an auto-loaded deferred item. If identity itself
	// is oversized, the original is still addressed by absolute index/revision.
	if len(s.ID) > budget {
		s.ID = ""
	}
	if len(s.ToolID) > budget {
		s.ToolID = ""
	}
	if len(s.ToolName) > budget {
		s.ToolName = Prefix(s.ToolName, 64)
	}
	n := jsonBytes(s)
	if !FitsItem(n, budget) && s.Display != nil {
		s.Display = nil
		n = jsonBytes(s)
	}
	if !FitsItem(n, budget) {
		s.Text, s.ToolHint = Prefix(s.Text, 48), Prefix(s.ToolHint, 48)
		n = jsonBytes(s)
	}
	if !FitsItem(n, budget) {
		s.Text, s.ToolHint, s.ToolID = "", "", ""
		s.ToolName = Prefix(s.ToolName, 64)
		n = jsonBytes(s)
	}
	if !FitsItem(n, budget) {
		s.ID = ""
		n = jsonBytes(s)
	}
	return s, n
}
