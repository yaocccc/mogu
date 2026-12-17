package tooldetail

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

// Stub only terminal primitives; dispatch and tool semantics run in this package.
// Parent render tests exercise the real highlighting, wrapping and ANSI hooks.
func testHooks(t *testing.T) Hooks {
	t.Helper()
	return Hooks{
		Line: func(text, color string, width int) []string {
			require.That(t, width >= 1, "nonpositive rendering width")
			return strings.Split(text, "\n")
		},
		Clean: func(s string) string { return s },
		CodeRows: func(source, path, language string, start, width int, theme config.Theme) []string {
			return []string{fmt.Sprintf("code:%s:%s:%d", path, language, start), source}
		},
		DiffRows:   func(diff string, width int, theme config.Theme) []string { return []string{diff} },
		DiffCounts: func(string) (int, int) { return 1, 1 },
	}
}

func TestDedicatedDispatchAndAliases(t *testing.T) {

	for _, tt := range []struct {
		name, args, details, text, want string
	}{
		{"functions.READ", `{"path":"a.go","offset":7}`, `{}`, "source", "code:a.go::7"},
		{"write", `{"path":"b.go","content":"saved source"}`, `{}`, "", "written b.go"},
		{"edit", `{"path":"c.go"}`, `{"diff":"-old\n+new"}`, "", "Diff · +1 −1"},
		{"bash", `{"command":"pwd"}`, `{"exitCode":0}`, "output", "code::bash:1"},
		{"shell", `{"cmd":"pwd"}`, `{}`, "output", "code::bash:1"},
		{"powershell", `{"script":"Get-Location"}`, `{}`, "output", "code::powershell:1"},
		{"codemode", `{"code":"await tools.read({})"}`, `{}`, "", "code::javascript:1"},
		{"future_tool", `{}`, `{"unknown":["retained"]}`, `{"answer":42}`, "Result\nanswer: 42"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			item := view.Item{ToolName: tt.name, Arguments: json.RawMessage(tt.args), Details: json.RawMessage(tt.details), Text: tt.text, HasResult: true}
			rows := Render(item, config.Theme{}, 0, testHooks(t))
			text := strings.Join(rows, "\n")
			require.Thatf(t, strings.Contains(text, tt.want), "missing %q in %s", tt.want, text)
			require.That(t, reflect.DeepEqual(rows, Render(item, config.Theme{}, 0, testHooks(t))) && string(item.Arguments) == tt.args && string(item.Details) == tt.details, "rendering mutated input or retained per-call state")
			require.That(t, tt.name != "future_tool" || strings.Contains(text, "retained"), "unknown detail lost")
		})
	}
}

// Placeholders distinguish a pending call, an empty result and missing input.
func TestDetailPlaceholders(t *testing.T) {
	for _, tt := range []struct {
		item          view.Item
		want, without string
	}{
		{view.Item{ToolName: "read"}, "waiting for result", ""},
		{view.Item{ToolName: "read", HasResult: true}, "empty result", "waiting"},
		{view.Item{ToolName: "edit"}, "waiting for changes", ""},
		{view.Item{ToolName: "write", Arguments: json.RawMessage(`{"content":""}`)}, "0 lines · 0 B", ""},
		{view.Item{ToolName: "write", Arguments: json.RawMessage(`{}`)}, "waiting for content", ""},
	} {
		text := strings.Join(Render(tt.item, config.Theme{}, 40, testHooks(t)), "\n")
		require.Thatf(t, strings.Contains(text, tt.want) && (tt.without == "" || !strings.Contains(text, tt.without)), "%+v: %s", tt.item, text)
	}
}

func TestSharedFailureAndMetadataFallback(t *testing.T) {
	item := view.Item{ToolName: "write", Error: true, Arguments: json.RawMessage(`{"path":"a.go","content":"not written"}`), Text: "permission denied", Details: json.RawMessage(`["future metadata"]`)}
	text := strings.Join(Render(item, config.Theme{}, 60, testHooks(t)), "\n")
	require.That(t, strings.HasPrefix(text, "Tool failed\npermission denied") && !(strings.Contains(text, "not written")) && strings.Contains(text, "future metadata"), text)
	for _, raw := range []string{`{"a":`, `{} {}`, `not json`} {
		_, ok := decodeJSON([]byte(raw))
		require.Thatf(t, !(ok), "accepted invalid result JSON: %s", raw)
	}
}
