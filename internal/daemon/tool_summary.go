package daemon

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/view"
)

func summarizeTool(v view.Item) bool {
	return !v.Running && (v.Role == "tool" || v.Role == "toolResult")
}

func previewPrefix(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit] + "…"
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
	if token == json.Delim('[') { // Codex file changes: [{path, diff}, ...]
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
			fallback = previewPrefix(key, 64) + ": …"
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
			if hint := strings.Join(strings.Fields(previewPrefix(s, 160)), " "); hint != "" {
				return hint
			}
		}
		if err != nil {
			break
		}
	}
	return fallback
}

func toolSummary(v view.Item, budget int) (view.Item, int) {
	s := view.Item{
		Source: v.Source, SegmentID: v.SegmentID, HistoryGap: v.HistoryGap,
		ID: v.ID, Role: v.Role, ToolID: v.ToolID, ToolName: v.ToolName,
		MessageIndex: v.MessageIndex, EstimatedTokens: v.EstimatedTokens,
		HasResult: v.HasResult, Error: v.Error, ToolSummary: true, Display: v.Display,
		ToolHint: toolHint(v.Arguments), Text: previewPrefix(v.Text, 256),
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
		s.ToolName = previewPrefix(s.ToolName, 64)
	}
	n := len(marshal(s))
	if n+2 > budget && s.Display != nil {
		s.Display = nil
		n = len(marshal(s))
	}
	if n+2 > budget {
		s.Text, s.ToolHint = previewPrefix(s.Text, 48), previewPrefix(s.ToolHint, 48)
		n = len(marshal(s))
	}
	if n+2 > budget {
		s.Text, s.ToolHint, s.ToolID = "", "", ""
		s.ToolName = previewPrefix(s.ToolName, 64)
		n = len(marshal(s))
	}
	if n+2 > budget {
		s.ID = ""
		n = len(marshal(s))
	}
	return s, n
}
