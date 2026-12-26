package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPluginUpdatePlanSummarySource(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	example, err := os.ReadFile("../../examples/plugins/updatePlan.lua")
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "updatePlan.lua"), example, 0600))
	m := plugin.New(dir, nil)
	defer m.Close()
	var views atomic.Pointer[toolview.Registry]
	bindToolViews(m, &views)
	require.NoError(t, m.Reload([]string{"updatePlan"}))
	widgets := m.Widgets()
	require.That(t, len(widgets) == 1 && widgets[0].EmptyText == "Empty" && !widgets[0].CountRows, widgets)
	r := views.Load()
	summaries, err := m.Summaries(t.Context(), "session", nil)
	require.NoError(t, err)
	require.That(t, len(summaries) == 1 && summaries[0].ID == "updatePlan.plan" && summaries[0].Title == "PLAN", summaries)
	source, ok := summaries[0].Source.(*toolview.Template)
	require.That(t, ok && source.Kind() == "summary", source)

	const args = `{"steps":[{"goal":"Review","status":"in_progress"}],"plan":[{"goal":"Ignore","status":"completed"}]}`
	for _, tc := range []struct {
		args, details string
		goals, labels []string
	}{
		{args, `{"plan":[{"goal":"Inspect","status":"completed"},{"goal":"Edit","status":"in_progress"},{"goal":"Test","status":"pending"}]}`,
			[]string{"Inspect", "Edit", "Test"}, []string{"completed", "in_progress", "pending"}},
		{args, `{"plan":[{"goal":"Build","status":"running"}]}`, []string{"Build"}, []string{"running"}},
		{args, `{"other":true}`, []string{"Review"}, []string{"in_progress"}},
		{`{"plan":[{"goal":"Start","status":"pending"}]}`, "", []string{"Start"}, []string{"pending"}},
		{`{"steps":[{"goal":"Missing"},{"goal":"Unknown","status":"paused"}]}`, "",
			[]string{"Missing", "Unknown"}, []string{"pending", "paused"}},
	} {
		item := view.Item{Role: "tool", ToolName: "ns.update_plan", Arguments: json.RawMessage(tc.args), Details: json.RawMessage(tc.details), Running: tc.details == ""}
		require.That(t, r.Display("pi", item) == nil, "summary plugin must not replace the tool card")
		blocks := r.Summary(source, "pi", []view.Item{item})
		require.That(t, len(blocks) == 1 && len(blocks[0].Rows) == len(tc.goals), blocks)
		require.That(t, blocks[0].Action == nil, blocks)
		for i, row := range blocks[0].Rows {
			require.That(t, row.Action == nil && len(row.Actions) == 0, row)
			goal := view.PluginSpan{Text: tc.goals[i]}
			marker := view.PluginSpan{Text: "☐", Tone: "muted"}
			switch tc.labels[i] {
			case "running", "in_progress":
				marker = view.PluginSpan{Text: "[loading]", Tone: "accent"}
			case "completed":
				marker = view.PluginSpan{Text: "✓", Tone: "success"}
				goal.Tone, goal.Strike = "muted", true
			}
			require.That(t, len(row.Spans) == 1 && row.Spans[0] == goal, row)
			require.That(t, len(row.Marker) == 1 && row.Marker[0] == marker && row.MarkerLabel == tc.labels[i], row)
		}
		require.That(t, r.Display("codex", item) == nil && r.Summary(source, "codex", []view.Item{item}) == nil)
	}
	for _, args := range []string{`{}`, `{"steps":[]}`, `{"plan":null}`} {
		item := view.Item{Role: "tool", ToolName: "update_plan", Arguments: json.RawMessage(args), Text: "updated"}
		require.That(t, r.Display("pi", item) == nil && r.Summary(source, "pi", []view.Item{item}) == nil, args)
	}

	// Clearing the plan must not revive the request or a previous plan.
	item := view.Item{Role: "tool", ToolName: "update_plan", Arguments: json.RawMessage(args)}
	plan := r.Summary(source, "pi", []view.Item{item})
	require.That(t, len(plan) == 1, plan)
	cleared := view.Item{Role: "tool", ToolName: "update_plan", Arguments: json.RawMessage(args), Details: json.RawMessage(`{"plan":[]}`)}
	require.That(t, r.Display("pi", cleared) == nil && r.Summary(source, "pi", []view.Item{item, cleared}) == nil, "cleared plan still visible")

	// A second source for the same tool must neither replace the inline card nor compete with the first source.
	other := filepath.Join(dir, "plugins", "alpha.lua")
	write := func(extra string) {
		t.Helper()
		require.NoError(t, os.WriteFile(other, []byte(`return {id="alpha",description="Test",onLoad=function(m)
			m.tools.register{driver={"pi"},tool="update_plan",expanded=true,card={
				title={first={{countBy="details.plan",key=".status"},
					{countBy="arguments.steps",key=".status",missing="pending",when={path="details.plan",exists=false}}}},
				blocks={{kind="text",value="Inline"}}}}
			m.summary.register("plan",{title="Other",source={driver={"pi"},tool="update_plan",
				card={`+extra+`blocks={{kind="text",value="Other"}}}}})
		end}`), 0600))
	}
	write("")
	require.NoError(t, m.Reload([]string{"updatePlan", "alpha"}))
	r = views.Load()
	write(`title="Unused",`)
	require.That(t, m.ReloadOne("alpha") != nil && views.Load() == r, "invalid source replaced registry")
	summaries, err = m.Summaries(t.Context(), "session", nil)
	require.NoError(t, err)
	require.That(t, len(summaries) == 2 && summaries[0].ID == "alpha.plan" && summaries[1].ID == "updatePlan.plan", summaries)
	inline := r.Display("pi", item)
	require.That(t, inline != nil && inline.Plugin == "alpha" && inline.Expanded && len(inline.Title) == 1 && inline.Title[0].Text == "1 in_progress", inline)
	require.That(t, len(inline.Blocks) == 1 && len(inline.Blocks[0].Spans) == 1 && inline.Blocks[0].Spans[0].Text == "Inline", inline)
	empty := r.Display("pi", cleared)
	require.That(t, empty != nil && len(empty.Title) == 0, empty)
	otherBlocks := r.Summary(summaries[0].Source.(*toolview.Template), "pi", []view.Item{item})
	require.That(t, len(otherBlocks) == 1 && len(otherBlocks[0].Spans) == 1 && otherBlocks[0].Spans[0].Text == "Other", otherBlocks)
	require.That(t, reflect.DeepEqual(r.Summary(summaries[1].Source.(*toolview.Template), "pi", []view.Item{item}), plan))

	// Simulate an older host exposing tools but no summary API.
	legacy := `local function example()
` + string(example) + `
end
return {id="updatePlan",description="Test",onLoad=function(m)
	example().onLoad({tools=m.tools})
end}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "updatePlan.lua"), []byte(legacy), 0600))
	require.NoError(t, m.Reload([]string{"updatePlan"}))
	require.That(t, views.Load().Display("pi", item) == nil)
}
