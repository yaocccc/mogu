// Ported from pi-goui internal/extensions/toolrender/cards/worker_test.go.

package cards_test

import (
	"encoding/json"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/tui/toolviews"
	"github.com/yaocccc/mogu/internal/tui/toolviews/cards"
	"github.com/yaocccc/mogu/internal/view"
	"slices"
	"strings"
	"testing"
)

func workerFixture() view.Item {
	return view.Item{ID: "w", Role: "tool", ToolName: "worker", HasResult: true, MessageIndex: 7, EstimatedTokens: 6000,
		Text:    `{"status":"failed","summary":["CONTENT MUST NOT OVERRIDE DETAILS"]}`,
		Details: json.RawMessage(`{"kind":"worker-ui","batchId":"batch-demo","snapshotAt":12000,"startedAt":1000,"total":2,"completed":1,"tasks":[{"index":0,"mode":"implement","objective":"Improve worker cards","status":"completed","requestedPreset":"normal","modelId":"provider/requested","sessionMode":"fork","startedAt":1000,"finishedAt":11000,"usage":{"input":102,"cacheRead":4052373,"cacheWrite":203797,"lastInput":124879,"output":32477,"turns":2},"activities":[{"id":"read-1","type":"tool","status":"completed","label":"read","detail":"render.go"}],"result":{"status":"completed","summary":["Implemented task cards"],"changed_files":[{"path":"worker.go","kind":"added"}],"validation":[{"command":"go test ./internal/core/render","result":"passed","details":"12 checks"}],"execution":{"actual_model_id":"provider/actual","route_debug":"HIDDEN ROUTING"}}},{"index":1,"mode":"test","objective":"Verify widths 中文","status":"blocked","requestedPreset":"fast","startedAt":10000,"usage":{"input":0,"output":0,"turns":0},"result":{"status":"blocked","summary":["Missing fixture"],"error":{"message":"Fixture unavailable"}}}]}`)}
}

func TestWorkerTitleAndObjectiveFallback(t *testing.T) {
	for _, title := range []any{nil, "", " \t ", "修复任务卡片"} {
		task := map[string]any{"mode": "scout", "objective": "Complete execution goal"}
		if title != nil {
			task["title"] = title
		}
		for _, authoritative := range []bool{true, false} {
			item := view.Item{ID: "title", Role: "tool", ToolName: "worker"}
			if authoritative {
				item.Details, _ = json.Marshal(map[string]any{"kind": "worker-ui", "tasks": []any{task}})
			} else {
				item.Arguments, _ = json.Marshal(map[string]any{"tasks": []any{task}})
			}
			rows, _ := testCards().WorkerDetailRows(item, testTheme(), cards.Options{}, 80)
			output := ansi.Strip(strings.Join(rows, "\n"))
			want := "Complete execution goal"
			if title == "修复任务卡片" {
				want = title.(string)
				require.That(t, !strings.Contains(output, "Complete execution goal"), "objective shown instead of title")
			}
			require.Thatf(t, strings.Contains(output, want), "title=%v authoritative=%v: %q", title, authoritative, output)
			require.That(t, testCards().WorkerData(item).Cards[0].Objective == "Complete execution goal", "objective changed")
		}
	}
}

func TestWorkerTaskRows(t *testing.T) {
	item := view.Item{ID: "w", Role: "tool", ToolName: "worker", Details: json.RawMessage(`{"kind":"worker-ui","batchId":"hidden-id","controlErrors":[{"message":"error"}],"tasks":[{"title":"这是很长的任务名称","mode":"executor","status":"completed","requestedPreset":"normal","result":{"summary":["HIDDEN"]}},{"mode":"executor","status":"running"}]}`)}
	renderer := testCards()
	theme := testTheme()
	theme.Dim = "#667788"
	rows, blocks := renderer.WorkerDetailRows(item, theme, cards.Options{}, 20)
	require.Thatf(t, len(rows) == 3 && len(blocks) == 2 && strings.Contains(ansi.Strip(rows[1]), "…") && strings.HasSuffix(ansi.Strip(rows[1]), "  normal") && ansi.StringWidth(rows[1]) == 20 && ansi.Strip(rows[2]) == "○ executor", "compact task rows: %q", rows)
	for i, b := range blocks {
		require.That(t, b.Start == i+1 && b.End == i+2 && !b.Foldable && b.Expanded, b)
	}
	marker := "\x1b[38;2;102;119;136m○"
	require.That(t, strings.HasPrefix(rows[2], marker), rows[2])
	header := render.Transcript([]view.Item{item}, theme, render.Options{Tools: toolviews.New(), Width: 100, ExpandTools: true}).FullText()
	require.That(t, strings.Contains(header, marker) && strings.Contains(ansi.Strip(header), "○ worker · 2 executor · running") && !strings.Contains(header, "hidden-id"), header)
}

func TestWorkerInspectorKeysFollowVisibleCards(t *testing.T) {
	item := view.Item{ID: "w", Role: "tool", ToolName: "worker", Details: json.RawMessage(`{"kind":"worker-ui","batchId":"b","tasks":[{"index":7},null,{"taskId":"dup"},{"taskId":"dup"},{"index":1}]}`)}
	doc := render.Transcript([]view.Item{item}, testTheme(), render.Options{Tools: toolviews.New(), Width: 100, Expanded: map[string]bool{"tool-group:w": true, "w": true}})
	var keys []string
	for _, b := range doc.Blocks {
		if b.Role == "workerTask" {
			require.Thatf(t, (b.InspectorParent == item.ID) == (b.InspectorTask != ""), "unexpected parent: %+v", b)
			keys = append(keys, b.InspectorTask)
		}
	}
	want := []string{"index:b:7", "", "", "index:b:1"}
	require.Thatf(t, slices.Equal(keys, want), "card keys = %q, want %q", keys, want)
}

func TestWorkerDetailsAuthoritativeAndTaskFolds(t *testing.T) {
	item := workerFixture()
	opts := render.Options{Tools: toolviews.New(), Width: 120, Expanded: map[string]bool{"tool-group:" + item.ID: true, item.ID: true}}
	doc := render.Transcript([]view.Item{item}, testTheme(), opts)
	plain := ansi.Strip(doc.FullText())
	for _, want := range []string{"worker · 1 implement, 1 test · blocked", "Improve worker cards  normal · 2 turns · ↑125k ↓32k · 10s │", "Verify widths 中文                              fast · 2s │", "↑125k ↓32k", "10s", "2s", "Improve worker cards"} {
		require.Thatf(t, strings.Contains(plain, want), "missing %q:\n%s", want, plain)
	}
	for _, hidden := range []string{"Implemented task cards", "Missing fixture", "batch-demo", "CONTENT MUST NOT", "HIDDEN ROUTING", "Fixture unavailable", "provider/actual", "fixture/model", "fork", "new"} {
		require.Thatf(t, !strings.Contains(plain, hidden), "fold/detail leak: %s", hidden)
	}
	for _, hidden := range []string{"worker.go", "go test ./internal/core/render", "12 checks"} {
		require.Thatf(t, !strings.Contains(plain, hidden), "detailed result leaked: %s", hidden)
	}
	parent := blockByID(t, doc, item.ID)
	require.Thatf(t, parent.End > parent.Start+1 && parent.Expanded, "expanded worker body should toggle: %+v", parent)
	for _, b := range doc.Blocks {
		require.That(t, b.Role != "workerTask" || (!b.Foldable && b.Expanded), "task must always be expanded and non-foldable")
	}
	opts.Expanded[item.ID] = false
	collapsed := render.Transcript([]view.Item{item}, testTheme(), opts)
	require.That(t, !(blockByID(t, collapsed, item.ID).Expanded) && !(strings.Contains(ansi.Strip(collapsed.FullText()), "Improve worker cards")), "card did not collapse")
}

func TestWorkerPartialSnapshotAndCompactPreview(t *testing.T) {
	item := workerFixture()
	item.Running = true
	item.Details = json.RawMessage(`{"kind":"worker-ui","snapshotAt":5000,"controlErrors":[{"message":"Cancel was rejected"}],"tasks":[{"index":4,"status":"running","mode":"scout","objective":"Inspect source","requestedPreset":"fast","startedAt":1000,"phase":"Reading source","activities":[{"type":"tool","status":"running","label":"read","detail":"src/main.go"}]}]}`)
	opts := render.Options{Tools: toolviews.New(), Width: 100}
	compact := render.Transcript([]view.Item{item}, testTheme(), opts)
	require.That(t, len(compact.Blocks) == 1 && !(compact.Blocks[0].Expanded) && !(strings.Contains(ansi.Strip(compact.FullText()), "Inspect source")) && !(strings.Contains(ansi.Strip(compact.FullText()), "╭─ worker ")), "collapsed running task leaked preview")
	opts.ExpandTools = true
	first := render.Transcript([]view.Item{item}, testTheme(), opts)
	second := render.Transcript([]view.Item{item}, testTheme(), opts)
	require.That(t, first.FullText() == second.FullText(), "history snapshot duration drifted")
	for _, s := range []string{"Inspect source  fast · 4s", "Cancel was rejected"} {
		require.That(t, strings.Contains(ansi.Strip(first.FullText()), s), s)
	}
}

func TestWorkerFallbackEnvelopesAndUnavailableMetrics(t *testing.T) {
	item := view.Item{ID: "legacy", Role: "tool", ToolName: "worker", HasResult: true, Arguments: json.RawMessage(`{"batchId":"saved-batch"}`), Text: `{"batchId":"saved-batch","status":"completed","tasks":[{"taskId":"a","status":"blocked"}],"result":{"results":[{"status":"blocked","summary":["Need authorization"],"execution":{"resolved_preset":"deep","actual_model_id":"fixture/model","usage":{"input":42,"output":17,"turns":1}}}]}}`}
	doc := render.Transcript([]view.Item{item}, testTheme(), render.Options{Tools: toolviews.New(), Width: 100, ExpandTools: true})
	plain := ansi.Strip(doc.FullText())
	for _, s := range []string{"worker · 1 tasks · blocked", "task  deep", "↓17"} {
		require.Thatf(t, strings.Contains(plain, s), "missing %q:\n%s", s, plain)
	}
	require.That(t, !strings.Contains(plain, "↑42"), "cumulative input shown as last input")
	require.That(t, !strings.Contains(plain, "0ms") && !strings.Contains(plain, "✓ worker"), "invented metrics or success")
	item.Arguments = json.RawMessage(`{"tasks":[{"mode":"review","objective":"Check safety","preset":"normal"}]}`)
	item.Running = true
	item.Text = ""
	item.HasResult = false
	plain = ansi.Strip(render.Transcript([]view.Item{item}, testTheme(), render.Options{Tools: toolviews.New(), Width: 100, ExpandTools: true}).FullText())
	require.That(t, strings.Contains(plain, "queued") && !(strings.Contains(plain, "1 turns")) && !(strings.Contains(plain, "0ms")), "arguments-only call invents progress")
	for _, status := range []string{"failed", "cancelled", "blocked"} {
		item.Running = false
		item.Text = `{"status":"` + status + `","error":"Rejected operation"}`
		plain = ansi.Strip(render.Transcript([]view.Item{item}, testTheme(), render.Options{Tools: toolviews.New(), Width: 100, ExpandTools: true}).FullText())
		require.That(t, strings.Contains(plain, status) && strings.Contains(plain, "Rejected operation"), plain)
	}
	item.Text = "Invalid response\nraw error evidence"
	item.Details = json.RawMessage(`{broken`)
	require.That(t, strings.Contains(ansi.Strip(render.Transcript([]view.Item{item}, testTheme(), render.Options{Tools: toolviews.New(), Width: 100, ExpandTools: true}).FullText()), "raw error evidence"), "non-JSON evidence lost")
}

func TestWorkerControlPayloadWithoutTasks(t *testing.T) {
	item := view.Item{ID: "cancel", Role: "tool", ToolName: "worker", HasResult: true,
		Arguments: json.RawMessage(`{"batchId":"missing","cancel":true}`),
		Details:   json.RawMessage(`{"kind":"worker-ui","tasks":[],"payload":{"status":"failed","error":"Batch not found"}}`),
		Text:      `{"summary":["UNTRUSTED CONTENT OVERRIDE"]}`}
	text := ansi.Strip(render.Transcript([]view.Item{item}, testTheme(), render.Options{Tools: toolviews.New(), Width: 80, ExpandTools: true}).FullText())
	require.That(t, strings.Contains(text, "failed") && strings.Contains(text, "Batch not found") && !strings.Contains(text, "UNTRUSTED CONTENT"), text)
}

func TestWorkerWidthsSanitizationAndGroupIndent(t *testing.T) {
	item := workerFixture()
	item.Details = json.RawMessage(`{"kind":"worker-ui","tasks":[{"index":0,"mode":"review\u001b[2J","objective":"中文👩‍💻 long path /src/a.go","status":"completed","requestedPreset":"normal","modelId":"a/model","result":{"summary":["safe\u001b]52;c;ATTACK\u0007"]}}]}`)
	items := []view.Item{item, {ID: "b", Role: "tool", ToolName: "bash", Text: "hello", HasResult: true}}
	for _, width := range []int{1, 2, 3, 5, 8, 12, 20, 40, 60, 80, 132} {
		doc := render.Transcript(items, testTheme(), render.Options{Tools: toolviews.New(), Width: width, ExpandTools: true})
		checkWidth(t, doc.FullText(), width)
		require.Thatf(t, !(strings.Contains(doc.FullText(), "\x1b[2J")) && !(strings.Contains(doc.FullText(), "\x1b]52")) && !(strings.Contains(doc.FullText(), "48;2;")), "unsafe style width=%d", width)
		if width >= 20 {
			lines := strings.Split(ansi.Strip(doc.FullText()), "\n")
			group := blockByID(t, doc, "tool-group:w")
			child := blockByID(t, doc, "w")
			gx := strings.Index(lines[group.Start], "⌄")
			cx := strings.Index(lines[child.Start], "⌄")
			if cx-gx != 2 {
				t.Fatalf("child indent=%d width=%d", cx-gx, width)
			}
			require.That(t, strings.Index(lines[child.Start+1], "╭") == cx, "result frame not aligned with call")
		}
	}
}
