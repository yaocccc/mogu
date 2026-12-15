package render

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func TestFileChangeResults(t *testing.T) {
	theme := testTheme()
	item := view.Item{ID: "f", Role: "tool", ToolName: "fileChange", HasResult: true, Text: "Completed · 3 files", Details: json.RawMessage(`{"status":"completed","summary":true,"future":"kept"}`), Arguments: json.RawMessage(`[
		{"path":"new.md","kind":{"type":"add"},"diff":"+ real content\n12 words\n"},
		{"path":"old.go","kind":{"type":"update","move_path":"new.go"},"diff":"@@ -5 +5 @@\n-old\n+new\n\nMoved to: new.go"},
		{"path":"gone","kind":{"type":"delete"},"diff":"- real content\n\u001b]52;c;payload\u0007safe"}
	]`)}
	require.That(t, toolActivityDefaultExpanded(item) && !genericTool("fileChange") && strings.Contains(toolPreview(item), "new.md"), "fileChange folding")
	rows := func(full bool, width int) string {
		t.Helper()
		var got []string
		if full {
			got = ToolResultRows(item, theme, width)
		} else {
			got = toolBody(item, theme, Options{ExpandTools: true}, width)
		}
		for _, row := range got {
			require.Thatf(t, ansi.StringWidth(row) <= width, "width %d overflow %q", width, row)
		}
		text := ansi.Strip(strings.Join(got, "\n"))
		require.That(t, !strings.Contains(text, "payload") && !strings.Contains(text, "Moved to:") && !strings.Contains(text, "Completed · 3 files"), text)
		return text
	}
	for _, full := range []bool{false, true} {
		for _, w := range []int{1, 9, 27, 80} {
			text := rows(full, w)
			if w != 80 {
				continue
			}
			for _, want := range []string{"Changes applied", "Add · new.md", "+2 −0", "+ real content", "12 words", "Move · old.go → new.go", "+1 −1", "Delete · gone", "- real content", "safe"} {
				require.Thatf(t, strings.Contains(text, want), "missing %q in %s", want, text)
			}
			require.That(t, strings.Contains(text, "kept") == full, "unrecognized metadata should survive in the inspector")
		}
	}
	item.Error = true
	item.Details = json.RawMessage(`{"status":"declined"}`)
	item.Text = "explicit error"
	theme.Language = i18n.Chinese
	for _, full := range []bool{false, true} {
		text := rows(full, 80)
		require.That(t, strings.Contains(text, "已拒绝") && strings.Contains(text, "explicit error") && !strings.Contains(text, "已应用") && strings.Contains(text, "12 words") == full, text)
	}
	item.Arguments = json.RawMessage(`[{"path":"legacy","diff":"-before\n+after"}]`)
	item.Details = nil
	item.Text, item.Error = "", false
	require.That(t, strings.Contains(rows(true, 80), "legacy  +1 −1") && strings.Contains(rows(false, 80), "after"), "legacy path + diff")
	item.Running, item.HasResult = true, false
	item.Arguments = json.RawMessage("[]")
	item.Details = json.RawMessage(`{"deferred":true}`)
	require.That(t, strings.Contains(rows(true, 80), "大补丁") && strings.Contains(rows(false, 80), "预览"), "large live patch")
}
