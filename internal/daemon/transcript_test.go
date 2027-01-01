package daemon

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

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
		Arguments: marshal(map[string]string{"path": strings.Repeat("界", 60)}), Text: strings.Repeat("文", 90)}
	before := marshal(v)
	want := view.Item{Source: "src", ID: "item", Role: "toolResult", ToolID: "call", ToolName: "read",
		MessageIndex: 7, EstimatedTokens: 90, Error: true, HasResult: true, Display: v.Display, ToolSummary: true,
		ToolHint: strings.Repeat("界", 53) + "…", Text: strings.Repeat("文", 85) + "…"}
	check := func(budget int) {
		t.Helper()
		got, n := toolSummary(v, budget)
		require.Thatf(t, reflect.DeepEqual(got, want) && n == len(marshal(want)), "budget %d: got %s (%d bytes)", budget, marshal(got), n)
	}
	// Cut each representation's exact array budget by one to force the next fallback.
	check(len(marshal(want)) + 2)
	budget := len(marshal(want)) + 1
	want.Display = nil
	check(budget)
	budget = len(marshal(want)) + 1
	want.Text, want.ToolHint = strings.Repeat("文", 16)+"…", strings.Repeat("界", 16)+"…"
	check(budget)
	budget = len(marshal(want)) + 1
	want.Text, want.ToolHint, want.ToolID = "", "", ""
	check(budget)
	budget = len(marshal(want)) + 1
	want.ID = ""
	check(budget)
	check(1)
	require.That(t, bytes.Equal(before, marshal(v)), "changed published tool")
}

func TestTranscriptDisplayBytes(t *testing.T) {
	v := view.Item{ID: "i", Role: "tool", Text: "quoted \""}
	base := len(marshal(v))
	require.That(t, toolDisplayBytes(nil) == 0)
	v.Display = &view.ToolDisplay{Plugin: "a<&>", Blocks: []view.DisplayBlock{{Kind: "text", Text: "界\n\u2028"}}}
	require.That(t, base+toolDisplayBytes(v.Display) == len(marshal(v)), "display field cost differs from wire JSON")
}

func TestDeferredItemExactBudget(t *testing.T) {
	v := view.Item{Source: "src", ID: "i", Role: "tool", ToolID: "<&>", ToolName: "read", Running: true,
		MessageIndex: 2, Display: &view.ToolDisplay{Plugin: "a<&>"}, Text: strings.Repeat("x", 4096)}
	n := len(marshal(v))
	want := v
	want.Text, want.DeferredBytes = "", n
	budget := len(marshal(want)) + 2
	require.That(t, reflect.DeepEqual(deferredItem(v, n, budget), want))
	want.ToolID = ""
	require.That(t, reflect.DeepEqual(deferredItem(v, n, budget-1), want), "tool ID must fit whole")
	want.ToolName = ""
	budget = len(marshal(want)) + 1
	want.Display = nil
	require.That(t, reflect.DeepEqual(deferredItem(v, n, budget), want), "identity without card")
}

func TestTranscriptPrefixBoundary(t *testing.T) {
	for limit, want := range []string{"…", "a…", "a…", "a…", "a界…", "a界…", "a界…", "a界…", "a界🙂"} {
		require.That(t, previewPrefix("a界🙂", limit) == want, limit)
	}
}
