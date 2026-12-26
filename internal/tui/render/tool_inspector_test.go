package render

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestVisualWrapWideClustersKeepStyles(t *testing.T) {
	t.Parallel()
	color := testTheme().Text
	for _, text := range []string{"中", "👩🏽‍💻", "1️⃣"} {
		rows := StyledLines(text, color, 1)
		require.Thatf(t, len(rows) == 1 && rows[0] == paint("�", color), "extra row or lost SGR for %q: %q", text, rows)
	}
	rows := StyledLines("a1️⃣b", color, 2)
	checkRowsWidth(t, rows, 2)
	require.Thatf(t, ansi.Strip(strings.Join(rows, "\n")) == "a\n1️⃣\nb" && strings.Join(rows, "") == paint("a1️⃣b", color), "split a keycap: %q", rows)
}

func TestConversationDrilldownCompleteToolBodies(t *testing.T) {
	t.Parallel()
	args, _ := json.Marshal(map[string]any{"path": "large.go", "content": "FIRST_SOURCE\n" + strings.Repeat("var word = \"完整 👩‍💻\"\n", 100) + "LAST_SOURCE"})
	items := []view.Item{
		{ID: "w", Role: "tool", ToolName: "write", Arguments: args, HasResult: true},
		{ID: "r", Role: "tool", ToolName: "read", Text: "FIRST_RESULT\n" + strings.Repeat("middle 👩‍💻\n", 100) + "LAST_RESULT", HasResult: true},
	}
	for _, width := range []int{1, 2, 20, 40, 60} {
		var rows []string
		for _, item := range items {
			rows = append(rows, ToolResultRows(item, testTheme(), width)...)
		}
		checkRowsWidth(t, rows, width)
		if width < 40 {
			continue
		}
		all := ansi.Strip(strings.Join(rows, "\n"))
		mustHave(t, all, "FIRST_SOURCE", "LAST_SOURCE", "FIRST_RESULT", "LAST_RESULT")
	}
}

func TestToolResultUnabridgedAndSafe(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 130) + "LAST_COLUMN"
	item := visualItem("write", map[string]any{"path": "file.go", "content": "FIRST_LINE\n" + strings.Repeat("middle\n", 30) + long}, nil, "written successfully")
	for _, width := range []int{1, 8, 45, 120} {
		rows := ToolResultRows(item, testTheme(), width)
		content := joinInspectorContent(rows)
		require.Thatf(t, strings.Contains(content, "FIRST_LINE") && strings.Contains(content, "LAST_COLUMN"), "truncated full tool at %d", width)
		checkRowsWidth(t, rows, width)
	}
	hostile := visualItem("bash", nil, nil, "before\x1b]52;c;ATTACK\a\x1b[2Jafter")
	output := strings.Join(ToolResultRows(hostile, testTheme(), 40), "\n")
	require.That(t, !strings.Contains(output, "\x1b]52") && !strings.Contains(output, "\x1b[2J"), "terminal injection")
}
func TestToolResultDoesNotWrapSyntheticPadding(t *testing.T) {
	t.Parallel()
	// Coloring a multiline block pads shorter lines to the longest line.
	// At inspector widths those spaces must not become empty output rows.
	text := "short\n" + strings.Repeat("x", 90) + "\n\n  tail  "
	item := visualItem("bash", nil, nil, text)
	rows := ToolResultRows(item, testTheme(), 30)
	var got []string
	for _, row := range rows {
		got = append(got, ansi.Strip(row))
	}
	want := []string{"Output", "short", strings.Repeat("x", 30), strings.Repeat("x", 30), strings.Repeat("x", 30), "", "  tail  "}
	require.Thatf(t, strings.Join(got, "\n") == strings.Join(want, "\n"), "unexpected padding/blank rows: got %#v, want %#v", got, want)
}

func TestToolResultPreservesSourceWhitespaceAcrossWidths(t *testing.T) {
	t.Parallel()
	source := "短行\n\n  " + strings.Repeat("中文👩‍💻", 12) + "\n\tindented\n \nlast\n"
	for _, failed := range []bool{false, true} {
		for _, width := range []int{1, 8, 18, 30, 58} {
			item := visualItem("bash", nil, nil, source)
			item.Error = failed
			got := ToolResultRows(item, testTheme(), width)
			var want []string
			if failed {
				want = append(want, visualWrap("Tool failed", width)...)
			} else {
				want = append(want, visualWrap("Output", width)...)
			}
			for _, line := range strings.Split(cleanCode(source), "\n") {
				want = append(want, visualWrap(line, width)...)
			}
			require.Thatf(t, ansi.Strip(strings.Join(got, "\n")) == strings.Join(want, "\n"), "whitespace changed at width %d, failed=%v", width, failed)
		}
	}
}

func TestToolResultDetailsWithoutPaddingRows(t *testing.T) {
	t.Parallel()
	item := view.Item{ToolName: "worker", Details: json.RawMessage(`{"summary":"xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx","count":1}`)}
	rows := ToolResultRows(item, testTheme(), 30)
	for _, row := range rows {
		require.That(t, strings.TrimSpace(ansi.Strip(row)) != "", "JSON details produced a synthetic blank row")
	}
	text := ansi.Strip(strings.Join(rows, ""))
	require.That(t, strings.Contains(text, strings.Repeat("x", 90)) && strings.Contains(text, `count: 1`), "structured content lost")
}

func TestToolResultEditWorkerAndError(t *testing.T) {
	t.Parallel()
	item := visualItem("edit", map[string]any{"path": "x.go", "oldText": "GUESSED", "newText": "GUESS_NEW"}, map[string]any{"diff": "-1 old value\n+1 AUTHORITATIVE"}, "done")
	text := inspectorText(item, 40)
	require.That(t, strings.Contains(text, "AUTHORITATIVE") && !strings.Contains(text, "GUESSED"), "ignored actual diff")
	item.Details = nil
	text = inspectorText(item, 80)
	require.That(t, strings.Contains(text, "not a recorded diff") && strings.Contains(text, "GUESSED") && strings.Contains(text, "GUESS_NEW"), "missing preview semantics")
	item.Error = true
	item.Text = "ERROR_MESSAGE"
	text = inspectorText(item, 40)
	require.That(t, strings.Contains(text, "ERROR_MESSAGE") && !strings.Contains(text, "GUESSED"), "error not prioritized")
	worker := view.Item{ToolName: "worker", Details: json.RawMessage(`{"kind":"worker-ui","tasks":[{"title":"Inspect source","result":{"summary":["RESULT_MARKER"]}}]}`)}
	text = inspectorText(worker, 80)
	require.That(t, strings.Contains(text, "RESULT_MARKER") && strings.Contains(text, "Inspect source"), "missing structured worker result")
}

func inspectorText(item view.Item, width int) string {
	return ansi.Strip(strings.Join(ToolResultRows(item, testTheme(), width), "\n"))
}

func TestInspectorSemanticSections(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		args, details map[string]any
		output        string
		want          []string
	}{
		{"read", map[string]any{"path": "source.go", "offset": 7}, map[string]any{"truncation": map[string]any{"content": "package main", "truncated": true}, "extra": "read metadata"}, "package main\n\n[Showing lines 7-7. Use offset=8 to continue.]", []string{"File · source.go · from line 7", "7 │ package main", "Use offset=8", "truncated: yes", "extra: read metadata"}},
		{"write", map[string]any{"path": "new.go", "content": "package main\n" + strings.Repeat("// middle\n", 25) + "// last"}, nil, "saved", []string{"written new.go", "1 │ package main", "27 │ // last", "Output", "saved"}},
		{"edit", map[string]any{"path": "change.go"}, map[string]any{"diff": "-1 old\n+1 new", "extra": map[string]any{"revision": "future"}}, "edited", []string{"Diff · +1 −1", "-1 old", "+1 new", "revision: future"}},
		{"bash", map[string]any{"command": "printf '%s' done"}, map[string]any{"exitCode": 0, "fullOutputPath": "/tmp/output.log"}, "done", []string{"Command", "printf", "Exit code", "0", "Output", "done", "fullOutputPath: /tmp/output.log"}},
		{"codemode", map[string]any{"code": "const n = 1;"}, map[string]any{"calls": []any{map[string]any{"name": "read", "status": "ok", "args": "{\"path\":\"file.go\"}", "result": map[string]any{"nested": "NESTED_RESULT"}, "durationMs": 42, "future": "UNKNOWN_FIELD"}}}, "Script completed\nWall time 1 seconds\nOutput:\nHELLO", []string{"Script", "const n = 1;", "Tool calls", "#1 · read", "Arguments", "file.go", "NESTED_RESULT", "durationMs: 42", "UNKNOWN_FIELD", "HELLO"}},
		{"custom", nil, map[string]any{"future": []any{"a", false, nil}}, `{"answer":{"value":42}}`, []string{"Result", "answer", "value: 42", "Details", "future", "• no", "• —"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item := visualItem(tt.name, tt.args, tt.details, tt.output)
			text := inspectorText(item, 100)
			for _, want := range tt.want {
				require.Thatf(t, strings.Contains(text, want), "missing %q:\n%s", want, text)
			}
			require.That(t, tt.name != "read" || strings.Count(text, "package main") == 1, "repeated read payload")
			require.That(t, tt.name != "edit" || strings.Count(text, "+1 new") == 1, "repeated diff payload")
		})
	}
}

// joinInspectorContent removes line-number gutters so assertions can find text split by wrapping.
func joinInspectorContent(rows []string) string {
	var joined strings.Builder
	for _, row := range rows {
		line := ansi.Strip(row)
		if _, content, ok := strings.Cut(line, "│ "); ok {
			line = content
		}
		joined.WriteString(line)
	}
	return joined.String()
}

func TestInspectorSectionsWidthSafetyAndFullUnknownValues(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 300) + "END_MARKER"
	items := []view.Item{
		visualItem("read", map[string]any{"path": "a.go"}, nil, long),
		visualItem("edit", nil, map[string]any{"diff": "-1 old\n+1 " + long}, ""),
		visualItem("codemode", map[string]any{"code": long}, map[string]any{"calls": []any{map[string]any{"name": "test", "args": long}}}, ""),
	}
	for _, width := range []int{1, 2, 8, 20, 56, 100} {
		for _, item := range items {
			rows := ToolResultRows(item, testTheme(), width)
			checkRowsWidth(t, rows, width)
			require.Thatf(t, strings.Contains(joinInspectorContent(rows), "END_MARKER"), "truncated %s at width %d", item.ToolName, width)
		}
	}
}

// Exercise the actual ANSI, grapheme and wrapping hooks through the public
// entry point, rather than the lightweight hooks used by individual renderers.

func TestInspectorFailureAndStreamingSections(t *testing.T) {
	t.Parallel()
	item := visualItem("bash", map[string]any{"command": "exit 2"}, map[string]any{"exitCode": 2}, "failure reason")
	item.Error = true
	text := inspectorText(item, 80)
	require.That(t, strings.HasPrefix(text, "Tool failed\nfailure reason") && strings.Contains(text, "exit 2") && strings.Contains(text, "✗ Exit code · 2"), text)
	item = visualItem("write", map[string]any{"path": "stream.go", "content": "partial"}, nil, "")
	item.Running = true
	item.HasResult = false
	if text := inspectorText(item, 80); !strings.Contains(text, "writing stream.go") || strings.Contains(text, "written") || !strings.Contains(text, "partial") {
		t.Fatal(text)
	}
	item.Running = false
	item.HasResult = true
	require.That(t, strings.Contains(inspectorText(item, 80), "written stream.go"), "missing final state")
	item = visualItem("custom", nil, nil, "")
	for _, raw := range []string{`["UNUSUAL",{"future":1}]`, `"UNUSUAL"`, `not-json-UNUSUAL`} {
		item.Details = json.RawMessage(raw)
		require.That(t, strings.Contains(inspectorText(item, 80), "UNUSUAL"), "lost non-object details")
	}
}
