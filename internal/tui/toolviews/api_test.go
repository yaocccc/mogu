package toolviews_test

// Tests for the toolviews entry points used by the TUI inspector (Mogu
// specific; the card behaviour itself is covered by the tests ported from
// pi-goui in cards/ and detail/).

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/toolviews"
	"github.com/yaocccc/mogu/internal/view"
)

func apiTheme() config.Theme {
	return config.Theme{Accent: "#b7915f", Border: "#756550", Muted: "#948672", Text: "#e0d4bd", Background: "#25231f", ToolBackground: "#292720", Success: "#a4ad81", Warning: "#d7ae72", Error: "#c77965", Thinking: "#a79b87"}
}

// A live batch as the Worker extension reports it while it runs: one task
// running with steps, one already finished with a conclusion.
func runningWorker() view.Item {
	return view.Item{ID: "call-w", Role: "tool", ToolName: "worker", Running: true, MessageIndex: 3,
		Arguments: json.RawMessage(`{"tasks":[{"mode":"scout","objective":"Inspect the parser"},{"mode":"executor","objective":"Fix the lexer"}]}`),
		Details: json.RawMessage(`{"kind":"worker-ui","batchId":"batch-7f3a","snapshotAt":75000,"startedAt":1000,"tasks":[` +
			`{"index":0,"mode":"scout","title":"Inspect the parser","status":"running","requestedPreset":"deep","startedAt":1000,"usage":{"lastInput":124879,"output":3200,"turns":4},"toolCalls":2,` +
			`"activities":[{"type":"tool","status":"completed","label":"read","detail":"parser.go"},{"type":"tool","status":"running","label":"bash","detail":"go test ./parser"}]},` +
			`{"index":1,"mode":"executor","title":"Fix the lexer","status":"completed","requestedPreset":"normal","startedAt":2000,"finishedAt":14000,"usage":{"lastInput":51000,"output":900,"turns":2},` +
			`"result":{"status":"completed","summary":["LEXER_FIXED_CONCLUSION"]}}]}`)}
}

func TestNewInstallsCardsAndDetails(t *testing.T) {
	tools := toolviews.New()
	if tools == nil || tools.Policy == nil || tools.Layout == nil || tools.Detail == nil || tools.FullDetail == nil {
		t.Fatalf("incomplete provider: %+v", tools)
	}
	item := runningWorker()
	doc := render.Transcript([]view.Item{item}, apiTheme(), render.Options{Tools: tools, Width: 110, ExpandTools: true})
	text := ansi.Strip(doc.FullText())
	for _, want := range []string{
		"worker · 2 tasks · running · batch-7f3a",
		"scout · deep · 4 turns · ↑125k ↓3k · 1m14s",
		"executor · normal · 2 turns · ↑51k ↓900 · 12s",
		"Inspect the parser", "Fix the lexer",
		"Activity", "read parser.go", "bash go test ./parser", "(running…)",
		"LEXER_FIXED_CONCLUSION",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in\n%s", want, text)
		}
	}
	// Each task is its own inspectable block of the batch card.
	var keys []string
	for _, b := range doc.Blocks {
		if b.InspectorTask != "" {
			if b.InspectorParent != item.ID {
				t.Fatalf("task block with parent %q", b.InspectorParent)
			}
			keys = append(keys, b.InspectorTask)
		}
	}
	if len(keys) != 2 || keys[0] == keys[1] {
		t.Fatalf("task blocks %v", keys)
	}
	// Without the provider the same item is a generic tool card.
	plain := ansi.Strip(render.Transcript([]view.Item{item}, apiTheme(), render.Options{Width: 110, ExpandTools: true}).FullText())
	if strings.Contains(plain, "2 tasks") {
		t.Fatal("worker card rendered without the provider")
	}
}

func TestInspectableCollectionOnlyWorker(t *testing.T) {
	for _, tc := range []struct {
		item view.Item
		want bool
	}{
		{view.Item{Role: "tool", ToolName: "worker"}, true},
		{view.Item{Role: "toolResult", ToolName: "worker"}, true},
		{view.Item{Role: "tool", ToolName: "mcp.worker"}, true},
		{view.Item{Role: "tool", ToolName: "bash"}, false},
		{view.Item{Role: "tool", ToolName: "workers"}, false},
		{view.Item{Role: "assistant", ToolName: "worker"}, false},
	} {
		if got := toolviews.InspectableCollection(tc.item); got != tc.want {
			t.Fatalf("%+v: %v", tc.item, got)
		}
	}
}

func TestWorkerTaskResolvesStableKeys(t *testing.T) {
	item := runningWorker()
	doc := render.Transcript([]view.Item{item}, apiTheme(), render.Options{Tools: toolviews.New(), Width: 110, ExpandTools: true})
	var keys []string
	for _, b := range doc.Blocks {
		if b.InspectorTask != "" {
			keys = append(keys, b.InspectorTask)
		}
	}
	if len(keys) != 2 {
		t.Fatalf("keys %v", keys)
	}
	titles := []string{}
	for _, key := range keys {
		task, title, ok := toolviews.WorkerTask(item, key)
		if !ok || task.ToolName != "worker" {
			t.Fatalf("key %q: %v %+v", key, ok, task)
		}
		var details struct{ Tasks []json.RawMessage }
		if json.Unmarshal(task.Details, &details) != nil || len(details.Tasks) != 1 {
			t.Fatalf("task %q not isolated: %s", key, task.Details)
		}
		titles = append(titles, title)
	}
	if !slices.Contains(titles, "Inspect the parser") || !slices.Contains(titles, "Fix the lexer") {
		t.Fatalf("titles %v", titles)
	}
	// The key survives a later snapshot (here: the batch finished).
	later := item
	later.Running, later.HasResult = false, true
	later.Details = json.RawMessage(strings.Replace(string(item.Details), `"status":"running"`, `"status":"completed"`, 1))
	if _, title, ok := toolviews.WorkerTask(later, keys[0]); !ok || title != titles[0] {
		t.Fatalf("key not stable across snapshots: %v %q", ok, title)
	}
	for _, key := range []string{"", "missing"} {
		if _, _, ok := toolviews.WorkerTask(item, key); ok {
			t.Fatalf("unknown key %q resolved", key)
		}
	}
	if _, _, ok := toolviews.WorkerTask(view.Item{Role: "tool", ToolName: "bash", Text: "x"}, keys[0]); ok {
		t.Fatal("non-worker item resolved")
	}
}

func TestWorkerTaskSummary(t *testing.T) {
	item := runningWorker()
	doc := render.Transcript([]view.Item{item}, apiTheme(), render.Options{Tools: toolviews.New(), Width: 110, ExpandTools: true})
	var key string
	for _, b := range doc.Blocks {
		if b.InspectorTask != "" {
			key = b.InspectorTask // the last one: the finished executor task
		}
	}
	task, _, ok := toolviews.WorkerTask(item, key)
	if !ok {
		t.Fatal("task not found")
	}
	rows := toolviews.WorkerTaskSummary(task, "子会话记录暂不可用", apiTheme(), 70, toolviews.New())
	text := ansi.Strip(strings.Join(rows, "\n"))
	if len(rows) < 3 || !strings.HasPrefix(text, "Brief details · full session record unavailable\n子会话记录暂不可用") {
		t.Fatalf("summary header:\n%s", text)
	}
	for _, want := range []string{"Fix the lexer", "LEXER_FIXED_CONCLUSION"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
	for _, row := range rows {
		if w := ansi.StringWidth(row); w > 70 {
			t.Fatalf("row wider than 70 (%d): %q", w, ansi.Strip(row))
		}
	}
	// A nil provider still yields the labelled fallback page.
	if rows := toolviews.WorkerTaskSummary(task, "reason", apiTheme(), 70, nil); len(rows) < 2 {
		t.Fatalf("nil tools: %v", rows)
	}
}
