package transcript

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	return data
}

func TestCanSummarize(t *testing.T) {
	for _, role := range []string{"tool", "toolResult"} {
		require.That(t, CanSummarize(view.Item{Role: role}), role)
		require.That(t, !CanSummarize(view.Item{Role: role, Running: true}), role)
	}
	require.That(t, !CanSummarize(view.Item{Role: "assistant", ToolName: "read", HasResult: true}))
}

func TestToolHintLookahead(t *testing.T) {
	large := strings.Repeat("x", 2<<20)
	for _, tc := range []struct{ args, want string }{
		{`[{"path":" a\tb ","diff":"` + large + `"}]`, "a b"},
		{`{"diff":"` + large + `","path":"too late"}`, "diff: …"},
		{`{"file":{},"query":"  first\n match ","path":"second"}`, "first match"},
		{`{"` + strings.Repeat("界", 22) + `":true}`, strings.Repeat("界", 21) + "…: …"},
		{`{"command":"incomplete`, "command: …"},
		{`[42]`, ""},
	} {
		require.That(t, toolHint(json.RawMessage(tc.args)) == tc.want, tc.want)
	}
}

func TestToolSummaryBudgetSteps(t *testing.T) {
	v := view.Item{Source: "src", ID: "item", Role: "toolResult", ToolID: "call", ToolName: "read",
		MessageIndex: 7, EstimatedTokens: 90, Error: true, HasResult: true, Display: &view.ToolDisplay{Plugin: "a<&>"},
		Arguments: mustJSON(t, map[string]string{"path": strings.Repeat("界", 60)}), Text: strings.Repeat("文", 90)}
	before := mustJSON(t, v)
	want := view.Item{Source: "src", ID: "item", Role: "toolResult", ToolID: "call", ToolName: "read",
		MessageIndex: 7, EstimatedTokens: 90, Error: true, HasResult: true, Display: v.Display, ToolSummary: true,
		ToolHint: strings.Repeat("界", 53) + "…", Text: strings.Repeat("文", 85) + "…"}
	check := func(budget int) {
		t.Helper()
		got, n := ToolSummary(v, budget)
		require.Thatf(t, reflect.DeepEqual(got, want) && n == len(mustJSON(t, want)), "budget %d: got %s (%d bytes)", budget, mustJSON(t, got), n)
	}
	// Cut each representation's exact array budget by one to force the next fallback.
	check(len(mustJSON(t, want)) + 2)
	budget := len(mustJSON(t, want)) + 1
	want.Display = nil
	check(budget)
	budget = len(mustJSON(t, want)) + 1
	want.Text, want.ToolHint = strings.Repeat("文", 16)+"…", strings.Repeat("界", 16)+"…"
	check(budget)
	budget = len(mustJSON(t, want)) + 1
	want.Text, want.ToolHint, want.ToolID = "", "", ""
	check(budget)
	budget = len(mustJSON(t, want)) + 1
	want.ID = ""
	check(budget)
	check(1)
	require.That(t, bytes.Equal(before, mustJSON(t, v)), "changed published tool")
}

func TestLazyToolSummaryMinimumBudget(t *testing.T) {
	const minHistoryBytes = 1 << 10
	v := view.Item{Role: "tool", ID: "id", ToolName: "bash", Text: strings.Repeat("<", 2000), Arguments: mustJSON(t, map[string]string{"command": strings.Repeat("<", 2000)})}
	for _, id := range []string{"id", strings.Repeat("<", 2000)} {
		v.ID = id
		s, n := ToolSummary(v, minHistoryBytes)
		require.That(t, s.ToolSummary && s.DeferredBytes == 0 && n == len(mustJSON(t, s)) && n+2 <= minHistoryBytes && s.Text != "" &&
			s.ToolHint != "", "escaped content would force automatic loading")
	}
	hint := toolHint(mustJSON(t, map[string]string{"command": strings.Repeat("界", 10000)}))
	require.That(t, utf8.ValidString(hint) && strings.HasPrefix(hint, "界") && strings.HasSuffix(hint, "…"), "expected a bounded command prefix")
}
