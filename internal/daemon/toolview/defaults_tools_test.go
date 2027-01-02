package toolview_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/view"
)

func defaultBlocksText(blocks []view.DisplayBlock) string {
	var lines []string
	for _, b := range blocks {
		lines = append(lines, b.Label, fixtureText(b.Spans), b.Text, defaultBlocksText(b.Blocks))
		for _, r := range b.Rows {
			lines = append(lines, fixtureText(r.Spans), fixtureText(r.Meta), defaultBlocksText(r.Blocks))
		}
	}
	return strings.Join(lines, "\n")
}

// These tools use generic cards unless a plugin opts in. Host registrations
// are keyed by driver and tool, not by the contents of a result.
func TestToolDefaultsDetailOnlyToolsAreGeneric(t *testing.T) {
	defaults, empty := toolview.Defaults(), toolview.WithDefaults()
	custom := toolview.WithDefaults(compile(t, "custom", `{"driver":["pi","codex"],"tool":"web_search","card":{"title":"Custom"}}`))
	for _, driver := range []string{"pi", "codex"} {
		for _, name := range []string{
			"update_plan", "ask_question", "web_search", "fetch_content",
			"get_search_content", "source_check", "web_enable", "obs_recall",
		} {
			if defaults.Has(driver, name) || empty.Has(driver, "functions."+name) {
				t.Fatalf("%s %s matched a host template", driver, name)
			}
		}

		for _, item := range []view.Item{
			{Role: "tool", ToolName: "web_search", Running: true},
			{Role: "tool", ToolName: "functions.web_search", HasResult: true, Text: "result", Details: json.RawMessage(`{"totalResults":5}`)},
			{Role: "tool", ToolName: "web_search", HasResult: true, ToolSummary: true},
		} {
			if defaults.Display(driver, item) != nil || empty.Display(driver, item) != nil {
				t.Fatalf("%s: unexpected default card for %+v", driver, item)
			}
			d := custom.Display(driver, item)
			if d == nil || d.Plugin != "custom" || fixtureText(d.Title) != "Custom" || len(d.Detail) != 0 || !d.GenericDetail {
				t.Fatalf("%s %s plugin override: %+v", driver, item.ToolName, d)
			}
		}
	}
}

func TestToolDefaultsCollab(t *testing.T) {
	r := toolview.Defaults()
	// Codex native.CollabFields.CollabDisplay uses the tool action as the
	// argument title and preserves the last known agent state in task titles.
	item := view.Item{ID: "collab", ToolName: "worker", Arguments: json.RawMessage(`{"title":"wait"}`), Details: json.RawMessage(`{"kind":"worker-ui","tasks":[
		{"index":0,"taskId":"thread-a","mode":"wait","title":"wait · thread-a","status":"completed","modelId":"m1","thinking":"high","objective":"Review changes","result":{"summary":["report\nline two"]}},
		{"index":1,"taskId":"thread-b","mode":"wait","title":"wait · running · thread-b","status":"unknown"}
	]}`)}
	d := r.Display("codex", item)
	if d == nil || fixtureText(d.Title) != "wait" || fixtureText(d.Badge) != "1/2 completed" || len(d.Blocks) != 1 || len(d.Blocks[0].Rows) != 2 {
		t.Fatalf("missing collaboration card: %+v", d)
	}
	rows := d.Blocks[0].Rows
	if rows[0].Key != "0" || rows[1].Key != "1" || fixtureText(rows[0].Meta) != "✓ Completed" || fixtureText(rows[1].Meta) != "? Unknown" {
		t.Fatal("wrong state or unexpected navigation", rows)
	}
	first := inspect(t, r, "codex", item, rows[0].Action)
	second := inspect(t, r, "codex", item, rows[1].Action)
	if strings.Contains(defaultBlocksText(first), "thread-b") || len(d.Detail) != 0 {
		t.Fatal("mixed tasks")
	}
	got := defaultBlocksText(first) + defaultBlocksText(second) + fixtureText(rows[1].Spans)
	for _, s := range []string{"Thread\nthread-a", "m1", "high", "Review changes", "report\nline two", "wait · running · thread-b", "unknown"} {
		if !strings.Contains(got, s) {
			t.Errorf("missing %q in %s", s, got)
		}
	}
	if r.Has("pi", "worker") || r.Display("pi", item) != nil {
		t.Fatal("collaboration default must not provide Pi worker")
	}
	if live := r.Usage("codex", "worker", "id", item.Details); len(live) > 0 {
		t.Fatal("unexpected usage extraction")
	}
	item.ToolSummary = true
	if summary := r.Display("codex", item); summary == nil || len(summary.Detail) != 0 || !reflect.DeepEqual(summary.Blocks, d.Blocks) {
		t.Fatal("summary did not preserve just the card", summary)
	}
	item.Details = json.RawMessage(`{"kind":"unrelated","tasks":[{}]}`)
	if r.Display("codex", item) != nil {
		t.Fatal("matched an unrelated worker payload")
	}
}
