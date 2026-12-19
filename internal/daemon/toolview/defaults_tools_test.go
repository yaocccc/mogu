// Defaults and fixtures ported from pi-goui internal/extensions/toolrender/detail/
// worker.go, worker_summary.go, worker_snapshot.go, their tests and
// toolrender/cards/worker.go and its tests (MIT, Copyright (c) 2026 cavaldos).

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

// These shared Pi/Codex tools have no host template: complete records, running
// or finished, bare or namespaced, keep the generic tool rendering when no
// plugin declares them. A plugin declaration still applies like any other tool.
func TestToolDefaultsDetailOnlyToolsAreGeneric(t *testing.T) {
	tools := []struct {
		name, args, details, text string
	}{
		{"ask_question", `{"questions":[{"label":"语言","question":"Languages?","options":["Go","TS"],"multiSelect":true}]}`,
			`{"questions":[{"question":"Languages?","answer":["TS"],"customAnswers":[]}]}`, "User selected TS"},
		{"web_search", `{"queries":["中文搜索"]}`,
			`{"queries":["中文搜索"],"queryCount":1,"successfulQueries":1,"totalResults":5,"searchId":"search-42","truncated":false}`, "PROVIDER_TEXT"},
		{"fetch_content", `{"url":"https://example.test"}`,
			`{"urls":["https://example.test"],"title":"Page","successful":1,"mode":"readable","responseId":"fetch-9","status":200}`, "page"},
		{"get_search_content", `{"responseId":"stored-1","findText":["中文"]}`,
			`{"url":"https://example.test","offset":0,"nextOffset":null,"returnedChars":50,"matches":[{"offset":3}]}`, "excerpt"},
		{"source_check", `{"claim":"Claim text"}`,
			`{"responseId":"research-1","artifact":{"claims":[{"claim":"Claim text","status":"unclear"}],"sources":[{"url":"https://example.test"}]}}`, "guidance"},
		{"web_enable", `{"tools":["web_search"]}`, `{"enabled":["web_search"]}`, "Enabled: web_search."},
		{"obs_recall", `{"id":"obs_abc","offset":0}`,
			`{"id":"obs_abc","offset":0,"nextOffset":9,"bytes":9,"lines":3,"eof":true}`, "[obs_recall id=obs_abc offset=0]\n中文😀"},
	}
	for _, tc := range tools {
		plugin := compile(t, "custom", `{"driver":["pi","codex"],"tool":"`+tc.name+`","card":{"title":"Custom"}}`)
		for _, driver := range []string{"pi", "codex"} {
			for _, name := range []string{tc.name, "functions." + tc.name} {
				for _, running := range []bool{true, false} {
					for _, summary := range []bool{false, true} {
						item := view.Item{Role: "tool", ToolName: name, Running: running, HasResult: !running, ToolSummary: summary,
							Arguments: json.RawMessage(tc.args), Details: json.RawMessage(tc.details), Text: tc.text}
						for _, r := range []*toolview.Registry{toolview.Defaults(), toolview.WithDefaults()} {
							if r.Has(driver, name) || r.Display(driver, item) != nil {
								t.Fatalf("%s %s running=%v summary=%v matched a default display", driver, name, running, summary)
							}
						}
						if string(item.Arguments) != tc.args || string(item.Details) != tc.details || item.Text != tc.text {
							t.Fatalf("%s %s: raw tool record changed: %+v", driver, name, item)
						}
						d := toolview.WithDefaults(plugin).Display(driver, item)
						if d == nil || d.Plugin != "custom" || fixtureText(d.Title) != "Custom" || len(d.Detail) != 0 || !d.GenericDetail {
							t.Fatalf("%s %s summary=%v plugin override: %+v", driver, name, summary, d)
						}
					}
				}
			}
		}
	}
}

// update_plan has no host template: cards and details use the generic tool
// rendering from the unchanged arguments, output and details. A plugin
// declaration still overrides it like any other tool.
func TestToolDefaultsPlanIsGeneric(t *testing.T) {
	const args = `{"plan":[{"step":"Proposed step","status":"pending"}],"progress":{"verification":["tests passed"]}}`
	const details = `{"task_status":"active","plan":[{"id":"a","goal":"Inspect","status":"completed"}]}`
	const text = "<sol-pi-plan task_status=\"active\">{}</sol-pi-plan>\nAdvice retained"
	plugin := compile(t, "steps", `{"driver":["pi","codex"],"tool":"update_plan","card":{"title":"Steps"}}`)
	for _, driver := range []string{"pi", "codex"} {
		for _, name := range []string{"update_plan", "functions.update_plan"} {
			for _, summary := range []bool{false, true} {
				item := view.Item{Role: "tool", ToolName: name, HasResult: true, ToolSummary: summary,
					Arguments: json.RawMessage(args), Details: json.RawMessage(details), Text: text}
				for _, r := range []*toolview.Registry{toolview.Defaults(), toolview.WithDefaults()} {
					if r.Has(driver, name) || r.Display(driver, item) != nil {
						t.Fatalf("%s %s matched a default display", driver, name)
					}
				}
				if string(item.Arguments) != args || string(item.Details) != details || item.Text != text {
					t.Fatalf("raw tool record changed: %+v", item)
				}
				d := toolview.WithDefaults(plugin).Display(driver, item)
				if d == nil || d.Plugin != "steps" || fixtureText(d.Title) != "Steps" || len(d.Detail) != 0 || !d.GenericDetail {
					t.Fatalf("%s %s summary=%v plugin override: %+v", driver, name, summary, d)
				}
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
	if rows[0].Key != "0" || rows[1].Key != "1" || rows[0].Open != nil || rows[1].Open != nil || fixtureText(rows[0].Meta) != "✓ Completed" || fixtureText(rows[1].Meta) != "? Unknown" {
		t.Fatal("wrong state or unexpected navigation", rows)
	}
	first, _ := inspect(t, r, "codex", item, rows[0].Action)
	second, _ := inspect(t, r, "codex", item, rows[1].Action)
	if strings.Contains(defaultBlocksText(first), "thread-b") || len(d.Detail) != 0 {
		t.Fatal("mixed tasks")
	}
	got := defaultBlocksText(first) + defaultBlocksText(second) + fixtureText(rows[1].Spans)
	for _, s := range []string{"Thread\nthread-a", "m1", "high", "Review changes", "report\nline two", "wait · running · thread-b", "unknown"} {
		if !strings.Contains(got, s) {
			t.Errorf("missing %q in %s", s, got)
		}
	}
	if r.Has("pi", "worker") || r.Display("pi", item) != nil || r.HasChildren("codex", "worker") {
		t.Fatal("collaboration default must not provide Pi worker or child sessions")
	}
	if live, final := r.Usage("codex", "worker", "id", item.Details); len(live)+len(final) > 0 {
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
