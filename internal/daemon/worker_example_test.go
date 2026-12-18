package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// Adapted from tests/fake_rpc.py and the Worker fixtures originally ported
// from pi-goui internal/extensions/toolrender. workerUsageServer loads and
// compiles the real example in an isolated daemon, not a test declaration.
const workerExampleLive = `{"kind":"worker-ui","batchId":"fixture-batch","status":"running",
  "startedAt":1000,"snapshotAt":3000,"total":2,"completed":0,"tasks":[
    {"index":7,"mode":"implement","title":"Port worker cards","objective":"Port worker cards objective",
     "status":"running","requestedPreset":"normal","modelId":"test/fixture-worker","thinking":"high","sessionMode":"fork",
     "startedAt":1000,"usage":{"input":20,"lastInput":2400,"output":650,"turns":2},
     "activities":[{"type":"tool","status":"running","label":"edit","detail":"cards.go"}],
     "transcript":{"version":1,"id":"00000000-0000-4000-8000-000000000001"}},
    {"index":1,"mode":"implement","title":"Verify inspector","objective":"Check inspector",
     "status":"queued","requestedPreset":"fast","modelId":"test/fixture-worker","sessionMode":"fork",
     "startedAt":1001,"usage":{"input":0,"lastInput":0,"output":0,"turns":0}}]}`

func workerExampleContains(t *testing.T, v any, want ...string) {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	for _, s := range want {
		require.Thatf(t, strings.Contains(string(b), s), "missing %q in %s", s, b)
	}
}

func workerExampleText(spans []view.PluginSpan) string {
	var text strings.Builder
	for _, span := range spans {
		text.WriteString(span.Text)
	}
	return text.String()
}

func workerExampleMarker(t *testing.T, row view.DisplayRow, glyph, tone, label string) {
	t.Helper()
	require.That(t, len(row.Marker) == 1 && row.Marker[0].Text == glyph && row.Marker[0].Tone == tone, row.Marker)
	require.That(t, row.MarkerLabel == label, row.MarkerLabel)
}

// Only a plain title, the latest activity preview and compact metrics
// accompany the marker. Detailed activity and reports stay in the task detail.
func workerExampleSingleLine(t *testing.T, rows []view.DisplayRow, hidden ...string) {
	t.Helper()
	encoded := string(marshal(rows))
	for _, row := range rows {
		require.That(t, len(row.Blocks) == 0 && len(row.Spans) == 1 && !row.Spans[0].Bold && row.Spans[0].Tone == "", row)
		require.That(t, !strings.ContainsAny(workerExampleText(row.Hint), "\r\n"), row.Hint)
		for _, span := range append(append([]view.PluginSpan{}, row.Hint...), row.Meta...) {
			require.That(t, span.Tone == "dim" && !span.Bold, row.Hint, row.Meta)
		}
	}
	for _, s := range hidden {
		require.Thatf(t, !strings.Contains(encoded, s), "card row shows %q: %s", s, encoded)
	}
}

// Full items carry a task index, not a custom batch inspector.
func workerExampleTasks(t *testing.T, d *view.ToolDisplay) []view.DisplayRow {
	t.Helper()
	require.That(t, d != nil && d.GenericDetail && len(d.Detail) == 1 && d.Detail[0].Kind == "list", d)
	rows := d.Detail[0].Rows
	for _, row := range rows {
		require.That(t, row.Open != nil && len(row.Meta) == 0 && row.Timer == nil, row)
		for _, block := range row.Blocks {
			require.That(t, block.Kind != "section", block)
		}
	}
	return rows
}

func TestWorkerExampleModeHeader(t *testing.T) {
	r := workerUsageServer(t).plugins.toolViews()
	item := view.Item{ToolName: "worker", Details: json.RawMessage(`{"kind":"worker-ui","status":"running",
		"startedAt":1000,"snapshotAt":42000,"total":4,"completed":1,"tasks":[
		{"index":0,"mode":"executor","title":"Port","status":"completed","startedAt":1000,"finishedAt":5000},
		{"index":1,"mode":"review","status":"running","startedAt":1000},null,
		{"index":2,"mode":"executor","status":"failed","startedAt":1000,"finishedAt":9000},
		{"index":3,"mode":"executor","status":"queued"}]}`)}
	d := r.Display("pi", item)
	// Modes keep their first appearance order; the host adds the tool name and timer.
	require.That(t, d != nil && workerExampleText(d.Title) == "3 executor 1 review" && len(d.Badge) == 0, d)
	for _, span := range d.Title {
		require.That(t, !span.Bold && span.Tone == "", d.Title)
	}
	require.That(t, d.Timer != nil && d.Timer.StartedAt == 1000 && d.Timer.FinishedAt == 42000, d.Timer)
	require.That(t, len(d.Blocks) == 1 && len(d.Blocks[0].Rows) == 4, d.Blocks)
	workerExampleSingleLine(t, d.Blocks[0].Rows, "tasks ·", "unsuccessful")
	require.That(t, len(workerExampleTasks(t, d)) == 4, d.Detail)
	card := string(marshal(view.ToolDisplay{Title: d.Title, Badge: d.Badge, Blocks: d.Blocks}))
	require.That(t, !strings.Contains(card, "1/4") && !strings.Contains(card, "unsuccessful"), card)
	item.ToolSummary = true
	lazy := r.Display("pi", item)
	require.That(t, lazy != nil && lazy.GenericDetail && lazy.Detail == nil && workerExampleText(lazy.Title) == "3 executor 1 review", lazy)
}

func TestWorkerExampleProjection(t *testing.T) {
	r := workerUsageServer(t).plugins.toolViews()
	h := &handle{}
	h.extensions.display.registry = r
	item := view.Item{ToolName: "functions.worker", Role: "tool", Running: true,
		Arguments: json.RawMessage(`{"tasks":[{"objective":"FROM_ARGS","constraints":"SECRET"}]}`),
		Text:      `{"summary":["FROM_TEXT"]}`, Details: json.RawMessage(workerExampleLive)}
	d := h.toolDisplay(item, false)
	require.That(t, d != nil && d.Plugin == "worker" && d.Expanded, d)
	require.That(t, workerExampleText(d.Title) == "2 implement" && len(d.Badge) == 0, d.Title, d.Badge)
	require.That(t, d.Timer != nil && d.Timer.StartedAt == 1000 && d.Timer.FinishedAt == 3000, d.Timer)
	require.That(t, len(d.Blocks) == 1 && len(d.Blocks[0].Rows) == 2, d.Blocks)
	row := d.Blocks[0].Rows[0]
	require.That(t, row.Spans[0].Text == "Port worker cards" && row.Timer.FinishedAt == 3000, row)
	workerExampleMarker(t, row, "[loading]", "accent", "running")
	require.That(t, workerExampleText(row.Hint) == "edit cards.go" && len(row.Hint) == 3, row.Hint)
	require.That(t, workerExampleText(row.Meta) == "normal · 2 turns · ↑2K ↓1K", row.Meta)
	queued := d.Blocks[0].Rows[1]
	workerExampleMarker(t, queued, "◇", "muted", "queued")
	require.That(t, len(queued.Hint) == 0 && workerExampleText(queued.Meta) == "fast · 0 turns · ↑0K ↓0K", queued)
	require.That(t, row.Open != nil && row.Open.Kind == "subsession" && row.Open.Task == 7, row.Open)
	workerExampleSingleLine(t, d.Blocks[0].Rows, "650", "Port worker cards objective")
	task := workerExampleTasks(t, d)[0]
	require.That(t, task.Open.Task == 7 && workerExampleText(task.Spans) == "Port worker cards", task)
	header := task.Open.Header
	require.That(t, len(header) == 2 && header[0].Kind == "field" && header[0].Label == "Model" &&
		workerExampleText(header[0].Spans) == "test/fixture-worker" && header[1].Kind == "field" &&
		header[1].Label == "Thinking" && workerExampleText(header[1].Spans) == "high", header)
	queuedHeader := workerExampleTasks(t, d)[1].Open.Header
	require.That(t, len(queuedHeader) == 1 && queuedHeader[0].Label == "Model", queuedHeader)
	intro := task.Open.Intro
	require.That(t, len(intro) == 1 && intro[0].Kind == "text" && workerExampleText(intro[0].Spans) == "Port worker cards objective", intro)
	workerExampleContains(t, task.Blocks, "edit", "cards.go")
	workerExampleContains(t, d.Detail, "Verify inspector")
	encoded := string(marshal(d))
	for _, secret := range []string{"FROM_ARGS", "SECRET", "FROM_TEXT", "00000000-0000-4000", "worker.transcript"} {
		require.Thatf(t, !strings.Contains(encoded, secret), "display leaked %q", secret)
	}
	lazy := h.toolDisplay(item, true)
	require.That(t, lazy != nil && lazy.GenericDetail && lazy.Detail == nil && lazy.Blocks[0].Rows[0].Open.Task == 7 && lazy.Blocks[0].Rows[0].Open.Intro == nil && lazy.Blocks[0].Rows[0].Open.Header == nil, lazy)
	require.That(t, string(item.Details) == workerExampleLive && item.Display == nil, "native item modified")

	rpc, children := r.Children("pi", item.ToolName, item.Details)
	require.That(t, rpc == "worker.transcript" && len(children) == 2, children)
	a, b := children[0], children[1]
	require.That(t, a.Index == 7 && a.Active && a.Model == "test/fixture-worker" && strings.Contains(string(a.Ref), "00000000-0000-4000"), a)
	require.That(t, b.Index == 1 && b.Active && b.Ref == nil, b)
	live, final := r.Usage("pi", item.ToolName, "call", item.Details)
	want := toolview.Live{ID: "fixture-batch:7", Input: 2400, Output: 650, Turns: 2}
	require.That(t, len(live) == 2 && live[0] == want && len(final) == 0, live)
	require.That(t, row.Open.Intro == nil && row.Open.Header == nil, "full card duplicates detail header or intro")
}

func TestWorkerExampleReplayMessages(t *testing.T) {
	r := workerUsageServer(t).plugins.toolViews()
	const format = `{"status":"completed | blocked | failed","summary":["结论与限制"],"validation":[{"command":"命令","result":"passed | failed | not_run","details":"简要证据"}],"acceptance":[{"criterion":"验收条件","result":"passed | failed | uncertain","evidence":"证据"}]}`
	const prompt = `仅执行当前任务契约；历史上下文不扩大权限，未列出的可选字段为空。
{"mode":"executor","sessionMode":"fork","objective":"Fix parser","cwd":"/work","allowedPaths":["parser.go","test/**"],"context":"Keep API","allowDelegation":true,"relevantFiles":["reader.go"],"forbiddenPaths":["keys/**"],"acceptanceCriteria":["Stable output"],"preExistingUserChanges":["notes.md"],"route":"PRIVATE"}
最终仅返回下列 JSON，空数组可省略，changed_files 由宿主计算；不输出隐藏思考或完整日志：
` + format
	const result = `{
		"status":"completed","summary":["Fixed parser","Kept API"],"changed_files":["parser.go"],
		"validation":[{"command":"make test","result":"passed","details":"12 checks"}],
		"acceptance":[{"criterion":"Stable output","result":"passed","evidence":"Snapshot compared"}],
		"findings":[{"severity":"P2","problem":"Missing fixture"}],"risks":[],"out_of_scope":["Deploy"],
		"recommended_next_action":["Retest"],"execution":{"secret":"PRIVATE"},"route":"PRIVATE","model":"PRIVATE"}`
	items := []view.Item{{Role: "user", Text: prompt}, {Role: "assistant", Text: result},
		{Role: "user", Text: format}, {Role: "assistant", Text: format}, {Role: "assistant", Text: "{}"},
		{Role: "user", Text: `{"mode":"executor","objective":""}`}, {Role: "user", Text: `{"objective":"No mode"}`}}
	got := r.ProjectMessages("worker", items, 8<<10)
	for i, item := range got {
		require.That(t, item.Text == items[i].Text && items[i].Display == nil, "changed native replay", i)
		if i >= 2 {
			require.That(t, item.Display == nil, "matched non-contract", i)
			continue
		}
		require.That(t, item.Display != nil && item.Display.Plugin == "worker", "missing layout", i)
		encoded := string(marshal(item.Display))
		for _, hidden := range []string{"PRIVATE", "结论与限制", "Risks"} {
			require.That(t, !strings.Contains(encoded, hidden), hidden, encoded)
		}
	}
	request, report := got[0].Display.Detail, got[1].Display.Detail
	workerExampleContains(t, request, "Fix parser", "Keep API", "executor", "fork", "/work", "true", `• parser.go\n• test/**`,
		"keys/**", "reader.go", "Stable output", "notes.md")
	workerExampleContains(t, report, "completed", `• Fixed parser\n• Kept API`, "parser.go", "make test", "passed", "12 checks",
		"Stable output", "Snapshot compared", "P2", "Missing fixture", "Deploy", "Retest")
	require.That(t, strings.Count(string(marshal(report)), "Fixed parser") == 1, report)
}

func TestWorkerExampleReport(t *testing.T) {
	r := workerUsageServer(t).plugins.toolViews()
	item := view.Item{ToolName: "worker", Role: "toolResult", Details: json.RawMessage(`{
  "kind":"worker-ui","batchId":"report","startedAt":1000,"finishedAt":6000,"status":"blocked",
  "controlErrors":[{"message":"Cancel was rejected"}],"tasks":[
    {"index":0,"mode":"executor","objective":"修复任务卡片","cwd":"/work","status":"completed",
     "requestedPreset":"normal","resolvedPreset":"fast","modelId":"provider/requested","thinking":"off","sessionMode":"new",
     "context":"Existing API","constraints":["No network"],"allowedPaths":["cards.go","test/**"],"forbiddenPaths":["keys/**"],
     "relevantFiles":["reader.go"],"acceptanceCriteria":["Stable output"],"verificationCommands":["make test"],
     "outputRequirements":["Use JSON"],"preExistingUserChanges":["notes.md"],
     "startedAt":1000,"finishedAt":5000,"usage":{"input":30,"lastInput":3000,"output":900,"turns":3},
     "result":{"status":"completed","summary":["WORKER_TASK_ONE_DONE","Second line"],
       "changed_files":[{"path":"cards.go","kind":"modified"},"plain.go"],
       "validation":[{"command":"go test ./...","result":"passed","details":"12 checks"}],
       "acceptance":[{"criterion":"Matches baseline","result":"passed","evidence":"Snapshot compared"}],
       "findings":[{"severity":"P2","problem":"Missing fixture"}],"risks":["No browser checks"],
       "out_of_scope":["Deploy"],"recommended_next_action":["Retest later"],
       "execution":{"actual_model_id":"provider/actual","route_debug":"HIDDEN ROUTING","usage":{"turns":4,"input":345,"cacheRead":12}}}},
    {"index":1,"title":"Verify inspector","status":"blocked","startedAt":2000,"preset":"legacy","usage":{"turns":1,"output":10},
     "result":{"status":"blocked","summary":"Need data","error":{"message":"Fixture unavailable"},
       "evidence":["Run log"],"changes":["Updated fixture"],"failures":["Timeout"]}}]}`)}
	d := r.Display("pi", item)
	require.That(t, d != nil && d.Timer != nil && d.Timer.FinishedAt == 6000 && len(d.Badge) == 0, d)
	// The second task has no mode.
	require.That(t, workerExampleText(d.Title) == "1 executor 1 task", d.Title)
	workerExampleContains(t, d.Blocks[0], "Cancel was rejected")
	rows := d.Blocks[1].Rows
	require.That(t, len(rows) == 2 && rows[0].Spans[0].Text == "executor" && rows[0].Timer.FinishedAt == 5000, rows)
	require.That(t, rows[1].Timer != nil && rows[1].Timer.FinishedAt == 6000, rows[1].Timer)
	workerExampleMarker(t, rows[0], "✓", "success", "completed")
	require.That(t, workerExampleText(rows[0].Meta) == "fast · 3 turns · ↑3K ↓1K", rows[0].Meta)
	workerExampleMarker(t, rows[1], "!", "danger", "blocked")
	require.That(t, rows[1].Spans[0].Text == "Verify inspector", rows[1])
	list := workerExampleTasks(t, d)
	require.That(t, len(list) == 2 && list[0].Open.Task == 0 && list[1].Open.Task == 1, list)
	workerExampleContains(t, list[0].Open.Intro, "修复任务卡片", "/work", "Existing API", "No network",
		"cards.go", "keys/**", "reader.go", "Stable output", "make test", "Use JSON", "notes.md")
	header := list[0].Open.Header
	require.That(t, len(header) == 2 && workerExampleText(header[0].Spans) == "provider/requested" &&
		workerExampleText(header[1].Spans) == "off", header)
	require.That(t, list[1].Open.Intro == nil && list[1].Open.Header == nil, list[1].Open)
	for _, block := range list[0].Open.Intro[1:] {
		if block.Label != "Working directory" && block.Label != "Context" {
			require.That(t, strings.HasPrefix(workerExampleText(block.Spans), "• "), block)
		}
	}
	workerExampleContains(t, list[0].Open.Intro, `• cards.go\n• test/**`)
	report := list[0].Blocks[0]
	require.That(t, report.Label == "Report" && workerExampleText(report.Spans) == "• WORKER_TASK_ONE_DONE\n• Second line", report)
	require.That(t, workerExampleText(list[0].Blocks[1].Spans) == "• {\"path\":\"cards.go\",\"kind\":\"modified\"}\n• plain.go", list[0].Blocks[1])
	workerExampleContains(t, list[0].Blocks, "Report", "WORKER_TASK_ONE_DONE", "Second line", "cards.go", "modified", "plain.go",
		"go test ./...", "passed", "12 checks", "Matches baseline", "Snapshot compared", "Missing fixture", "No browser checks", "Deploy", "Retest later")
	workerExampleContains(t, list[1].Blocks, "Need data", "Run log", "Updated fixture", "Timeout", "Fixture unavailable")
	for _, hidden := range []string{"HIDDEN ROUTING", "provider/actual", "legacy", "fast", "Status", "Session mode"} {
		require.Thatf(t, !strings.Contains(string(marshal(d.Detail)), hidden), "unexpected task metadata %q", hidden)
	}
	_, final := r.Usage("pi", item.ToolName, "call", item.Details)
	require.That(t, len(final) == 2 && final[0].ID == "report:0" && final[0].Turns == 4 && final[0].At == 5000 && final[0].Model == "actual", final)
	require.That(t, final[1].Turns == 1 && final[1].At == 6000, final)
	// The second task has no latest input: no cumulative or report fallback.
	require.That(t, workerExampleText(rows[1].Meta) == "legacy · 1 turns · ↑— ↓<1K", rows[1].Meta)
	workerExampleSingleLine(t, rows, "WORKER_TASK_ONE_DONE", "Need data", "Second line", "345", "900")
	encoded := string(marshal(d.Detail))
	for _, marker := range []string{"WORKER_TASK_ONE_DONE", "Need data", "Fixture unavailable", "修复任务卡片", "provider/requested"} {
		require.Thatf(t, strings.Count(encoded, marker) == 1, "expected one copy of %q in full display", marker)
	}
}

func TestWorkerExampleFoldedOutcomes(t *testing.T) {
	r := workerUsageServer(t).plugins.toolViews()
	for _, status := range []string{`"status":"completed",`, `"payload":{"status":"completed"},`, ""} {
		item := view.Item{ToolName: "worker", HasResult: true, Details: json.RawMessage(`{
			"kind":"worker-ui",` + status + `
			"tasks":[{"status":"completed"},{"status":"completed","result":{"status":"failed"}},
				{"status":"blocked","result":{"status":"blocked"}},{"status":"canceled"},{"status":"cancelled"}]}`)}
		d := r.Display("pi", item)
		require.That(t, d != nil && workerExampleText(d.Title) == "5 task" && len(d.Badge) == 0, d)
		require.That(t, len(workerExampleTasks(t, d)) == 5, d.Detail)
		rows := d.Blocks[0].Rows
		require.That(t, len(rows) == 5, rows)
		workerExampleMarker(t, rows[1], "!", "danger", "failed")
		workerExampleMarker(t, rows[3], "⊘", "muted", "canceled")
		workerExampleMarker(t, rows[4], "⊘", "muted", "cancelled")
	}
}

func TestWorkerExampleFinalMetricsAndActivity(t *testing.T) {
	r := workerUsageServer(t).plugins.toolViews()
	item := view.Item{ToolName: "worker", Details: json.RawMessage(`{
		"kind":"worker-ui","status":"completed","startedAt":1000,"snapshotAt":4000,
		"payload":{"message":"Task interrupted","reason":"Missing permissions"},
		"tasks":[{"status":"blocked","startedAt":1500,"phase":"testing","thinking":"low",
			"activities":[{"type":"tool","label":"edit","status":"completed","detail":"parser.go"},
				{"type":"thinking","label":"run","status":"failed","detail":"make test"}],
			"result":{"status":"blocked","execution":{"actual_model_id":"private/model","usage":{"turns":3,"input":1600,"output":457}}}}]}`)}
	d := r.Display("pi", item)
	require.That(t, d != nil && d.Timer.FinishedAt == 4000, d)
	row := d.Blocks[0].Rows[0]
	require.That(t, row.Timer.FinishedAt == 4000, row)
	workerExampleMarker(t, row, "!", "danger", "blocked")
	// Turns and output fall back to the report; context input never uses cumulative input.
	require.That(t, workerExampleText(row.Meta) == "— · 3 turns · ↑— ↓<1K", row.Meta)
	require.That(t, workerExampleText(row.Hint) == "run make test", row.Hint)
	workerExampleSingleLine(t, d.Blocks[0].Rows, "Turns", "1.6k", "457", "edit", "parser.go")
	task := workerExampleTasks(t, d)[0]
	require.That(t, task.Open.Intro == nil, task.Open.Intro)
	header := task.Open.Header
	require.That(t, len(header) == 1 && header[0].Label == "Thinking" && workerExampleText(header[0].Spans) == "low", header)
	require.That(t, !strings.Contains(string(marshal(d)), "private/model"), "execution model leaked")
	workerExampleContains(t, task.Blocks, "edit", "parser.go", "run", "make test")
	require.That(t, !strings.Contains(string(marshal(d.Detail)), "Task interrupted"), "duplicated batch payload")
	workerExampleContains(t, item.Details, "Task interrupted", "Missing permissions")
}

func TestWorkerExampleActivityPreview(t *testing.T) {
	r := workerUsageServer(t).plugins.toolViews()
	long := strings.Repeat("界", 120)
	item := view.Item{ToolName: "worker", Details: json.RawMessage(fmt.Sprintf(`{
		"kind":"worker-ui","tasks":[
			{"title":"Check","status":"completed","requestedPreset":"normal","usage":{"turns":12,"input":90000,"lastInput":24000,"output":3000},
			 "activities":[{"label":"bash\nmore label","detail":"%s\nmore detail","arguments":"RAW_ARGS","result":"RAW_RESULT"}]},
			{"status":"running","result":{"status":"unrecognized"},
			 "activities":[{"type":"tool","label":"read","detail":"old.go","status":"completed"},
				{"type":"phase","detail":false,"status":"failed"},{"status":"running","detail":{"step":2}},
				{"detail":["one",false,0,null,{"step":2},[3]]},{"detail":[]},{"detail":0},
				{"detail":""},{"detail":null},{"type":"notice"}]}]}`, long))}
	d := r.Display("pi", item)
	require.That(t, d != nil && len(d.Blocks) == 1 && len(d.Blocks[0].Rows) == 2, d)
	rows := d.Blocks[0].Rows
	workerExampleMarker(t, rows[0], "✓", "success", "completed")
	require.That(t, workerExampleText(rows[0].Hint) == "bash… "+strings.Repeat("界", 96)+"…", rows[0].Hint)
	require.That(t, workerExampleText(rows[0].Meta) == "normal · 12 turns · ↑24K ↓3K", rows[0].Meta)
	workerExampleMarker(t, rows[1], "⊘", "muted", "unrecognized")
	require.That(t, len(rows[1].Hint) == 0 && workerExampleText(rows[1].Meta) == "— · — turns · ↑— ↓—", rows[1])
	workerExampleSingleLine(t, rows, "more label", "more detail", "old.go", "RAW_ARGS", "RAW_RESULT")
	workerExampleContains(t, d.Detail, "more label", long, "more detail", "read", "old.go")
	tasks := workerExampleTasks(t, d)
	require.That(t, rows[0].Open.CollapseTools && tasks[0].Open.CollapseTools, "tools should start folded")
	activity := tasks[0].Blocks[1].Rows[0]
	require.That(t, activity.Collapsed && workerExampleText(activity.Hint) == strings.Repeat("界", 96)+"…", activity)
	require.That(t, strings.TrimSpace(workerExampleText(activity.Blocks[0].Spans)) == long+"\nmore detail", activity)
	blocks := tasks[1].Blocks
	require.That(t, workerExampleText(blocks[0].Spans) == "1 completed 1 failed 1 running 6 unknown", blocks)
	activities := blocks[1].Rows
	wantActivities := []struct{ label, detail string }{
		{"✓ read", "old.go"},
		{"✗ phase", "false"},
		{"▶ Activity", `{"step":2}`},
		{"• Activity", `["one",false,0,null,{"step":2},[3]]`},
		{"• Activity", "[]"},
		{"• Activity", "0"},
		{"• Activity", ""},
		{"• Activity", ""},
		{"• notice", ""},
	}
	require.That(t, len(activities) == len(wantActivities), activities)
	for i, want := range wantActivities {
		a := activities[i]
		require.That(t, a.Collapsed && workerExampleText(a.Spans) == want.label, a)
		if want.detail == "" {
			require.That(t, len(a.Hint)+len(a.Blocks) == 0, a)
		} else {
			require.That(t, len(a.Blocks) == 1 && strings.TrimSpace(workerExampleText(a.Blocks[0].Spans)) == want.detail, a)
		}
	}
}

func TestWorkerExampleGuards(t *testing.T) {
	r := workerUsageServer(t).plugins.toolViews()
	for _, tc := range []struct{ driver, name, details string }{
		{"codex", "worker", workerExampleLive}, // independent host view, never this plugin
		{"pi", "not_worker", workerExampleLive},
		{"pi", "worker", strings.Replace(workerExampleLive, "worker-ui", "other", 1)},
		{"pi", "worker", `{"tasks":[{"index":1,"status":"running"}]}`},
		{"pi", "worker", `{"kind":"worker-ui",`},
	} {
		item := view.Item{ToolName: tc.name, Details: json.RawMessage(tc.details)}
		d := r.Display(tc.driver, item)
		require.That(t, d == nil || d.Plugin != "worker", d)
		rpc, children := r.Children(tc.driver, tc.name, item.Details)
		require.That(t, rpc == "" && len(children) == 0, children)
		live, final := r.Usage(tc.driver, tc.name, "call", item.Details)
		require.That(t, len(live)+len(final) == 0, live)
	}
	item := view.Item{ToolName: "worker", Arguments: json.RawMessage(`{"tasks":[{"title":"Forged"}]}`),
		Details: json.RawMessage(`{"kind":"worker-ui","payload":{"error":"Missing task"}}`)}
	d := r.Display("pi", item)
	// No rows or other card content: fall back to the native item, including its error.
	require.That(t, d == nil, d)
	workerExampleContains(t, item.Details, "Missing task")
	_, children := r.Children("pi", item.ToolName, item.Details)
	require.That(t, len(children) == 0, children)
	item.Details = json.RawMessage(`{"kind":"worker-ui","tasks":[null,
		{"objective":"No descriptor","status":"running","startedAt":1000},
		{"index":9,"status":"queued","transcript":"invalid","result":{"status":"failed"}}]}`)
	d = r.Display("pi", item)
	require.That(t, d != nil && len(d.Blocks[0].Rows) == 2 && workerExampleText(d.Title) == "2 task", d)
	detail := workerExampleTasks(t, d)
	require.That(t, len(detail) == 2 && detail[0].Open.Task == 1 && detail[1].Open.Task == 9, detail)
	workerExampleContains(t, detail[0].Open.Intro, "No descriptor")
	rows := d.Blocks[0].Rows
	require.That(t, rows[0].Open.Task == 1 && rows[0].Timer.FinishedAt == 0, rows[0])
	require.That(t, rows[1].Open.Task == 9 && rows[0].Spans[0].Text == "Task", rows)
	workerExampleMarker(t, rows[1], "!", "danger", "failed")
	workerExampleMarker(t, rows[0], "[loading]", "accent", "running")
	_, children = r.Children("pi", item.ToolName, item.Details)
	require.That(t, len(children) == 2 && children[0].Index == 1 && children[0].Ref == nil, children)
	require.That(t, children[1].Index == 9 && string(children[1].Ref) == `"invalid"`, children)
}

func TestWorkerExampleTwelveTaskActions(t *testing.T) {
	r := workerUsageServer(t).plugins.toolViews()
	activities := []struct{ label, detail string }{
		{"bash", "make test PKG=./internal/daemon RUN='Worker|ToolDisplay|PluginToolView' JOBS=2 MOGU_CPUS=4"},
		{"thinking", "正在检查任务详情是否能在历史刷新后继续显示实时思考与执行记录，并确认无记录时只回退到当前任务的报告和相关上下文，不影响批次内其他任务。"},
	}
	var tasks []string
	for i := range 12 {
		a := activities[i%len(activities)]
		tasks = append(tasks, fmt.Sprintf(`{"index":%d,"title":"检查历史刷新后的任务详情 %d","mode":"executor",
			"objective":"Objective %d","status":"running","startedAt":1720000001000,"requestedPreset":"normal",
			"usage":{"turns":12,"lastInput":24000,"output":3000},
			"activities":[{"label":%q,"detail":%q}],
			"transcript":{"version":1,"id":"00000000-0000-4000-8000-%012d"}}`, i, i, i, a.label, a.detail, i))
	}
	item := view.Item{ToolName: "worker", Details: json.RawMessage(`{"kind":"worker-ui","startedAt":1720000000000,
		"snapshotAt":1720000003000,"tasks":[` + strings.Join(tasks, ",") + `]}`)}
	full := r.Display("pi", item)
	item.ToolSummary = true
	lazy := r.Display("pi", item)
	require.That(t, lazy != nil && lazy.GenericDetail && lazy.Detail == nil && len(marshal(lazy)) <= 8<<10, "lost 12-task card")
	require.That(t, len(lazy.Blocks) == 1 && lazy.Blocks[0].Omitted == 0 && len(lazy.Blocks[0].Rows) == 12, lazy)
	detail := workerExampleTasks(t, full)
	require.That(t, len(detail) == 12 && len(marshal(full.Detail)) <= 64<<10, "lost full task index")
	card := *full
	card.Detail = nil
	require.That(t, string(marshal(card)) == string(marshal(lazy)), "full and lazy card differ")
	_, children := r.Children("pi", item.ToolName, item.Details)
	require.That(t, len(children) == 12, children)
	for i, row := range lazy.Blocks[0].Rows {
		require.That(t, row.Open != nil && row.Open.Task == i && row.Open.Intro == nil, row)
		require.That(t, row.Timer != nil && row.Timer.FinishedAt == 1720000003000, row)
		require.That(t, workerExampleText(row.Meta) == "normal · 12 turns · ↑24K ↓3K", row.Meta)
		a := activities[i%len(activities)]
		require.That(t, workerExampleText(row.Hint) == a.label+" "+a.detail, row.Hint)
		workerExampleMarker(t, row, "[loading]", "accent", "running")
		require.That(t, detail[i].Open.Task == i && children[i].Index == i && children[i].Active, children[i])
		workerExampleContains(t, detail[i].Open.Intro, fmt.Sprintf("Objective %d", i))
	}
}

func TestWorkerExampleNoRecordingFailure(t *testing.T) {
	r := workerUsageServer(t).plugins.toolViews()
	item := view.Item{ToolName: "worker", Details: json.RawMessage(`{"kind":"worker-ui","tasks":[
		{"index":11,"title":"Verify","status":"failed","error":{"message":"Start rejected"},
		 "context":{"path":"a.go"},"activities":[{"label":"read","detail":"a.go"}]},
		{"index":3,"status":"failed","result":"Text report"},
		{"index":6,"status":"blocked","error":"Missing input","result":{"error":{"message":"Missing input"},
		 "validation":"skipped","acceptance":{"criterion":"Legacy"},"execution":{"route":"PRIVATE"}}},
		{"index":7,"status":"blocked","result":{"status":"blocked","summary":["Access denied"],
		 "failure":{"category":"worker_blocked","reason":"Access denied","next_action":"Check access"}}}]}`)}
	d := r.Display("pi", item)
	rows := workerExampleTasks(t, d)
	require.That(t, len(rows) == 4 && rows[0].Open.Task == 11 && rows[1].Open.Task == 3 && rows[2].Open.Task == 6 && rows[3].Open.Task == 7, rows)
	require.That(t, workerExampleText(rows[0].Open.Intro[0].Spans) == `{"path":"a.go"}`, rows[0].Open.Intro)
	workerExampleContains(t, rows[0].Blocks, "read", "a.go", "Start rejected")
	workerExampleContains(t, rows[1].Blocks, "Text report")
	require.That(t, strings.Count(string(marshal(rows[2].Blocks)), "Missing input") == 1, rows[2])
	workerExampleContains(t, rows[2].Blocks, "skipped", "Legacy")
	require.That(t, strings.Count(string(marshal(rows[3].Blocks)), "Access denied") == 1, rows[3])
	workerExampleContains(t, rows[3].Blocks, "worker_blocked", "Check access")
	require.That(t, !strings.Contains(string(marshal(rows)), "PRIVATE"), rows[2])
}

func TestWorkerExampleLongBatch(t *testing.T) {
	r := workerUsageServer(t).plugins.toolViews()
	var paths []string
	for i := range 24 {
		paths = append(paths, fmt.Sprintf("internal/daemon/extensions/subsession/fixtures/session_%02d_test.go", i))
	}
	objective := strings.Repeat("Check that the inspector follows the selected task across history refreshes and keeps the recording read-only. ", 10)
	context := strings.Repeat("The parent session may be resumed while a task streams activity. Check the saved recording before and after restoring the transcript. ", 10)
	summary := strings.Repeat("Verified that the selected recording remains visible after refresh. ", 16)
	var tasks []map[string]any
	for i := range 5 {
		task := map[string]any{
			"index": i, "mode": "executor", "sessionMode": "fork", "status": "completed",
			"objective": objective, "context": context, "allowedPaths": paths, "relevantFiles": paths[:8],
			"requestedPreset": "normal", "modelId": "provider/model", "startedAt": 1000 + i, "finishedAt": 8000,
			"usage":      map[string]int{"turns": 12, "lastInput": 20000, "output": 800},
			"activities": []any{map[string]any{"label": "verify", "status": "completed", "detail": "make test"}},
			"result":     map[string]any{"status": "completed", "summary": []string{summary, fmt.Sprintf("Task %d checked", i)}},
		}
		if i%2 == 0 {
			task["title"] = fmt.Sprintf("Check recording %d", i)
		}
		tasks = append(tasks, task)
	}
	item := view.Item{ToolName: "worker", Details: marshal(map[string]any{
		"kind": "worker-ui", "status": "completed", "batchId": "long-batch", "tasks": tasks,
	})}
	full := r.Display("pi", item)
	item.ToolSummary = true
	lazy := r.Display("pi", item)
	require.That(t, lazy != nil && lazy.Detail == nil && len(lazy.Blocks[0].Rows) == 5, "lost long batch summary")
	encoded := string(marshal(lazy))
	require.That(t, len(encoded) <= 8<<10, "verbose card")
	workerExampleSingleLine(t, lazy.Blocks[0].Rows, summary[:40], "Task 0 checked", "20k")
	for i, row := range lazy.Blocks[0].Rows {
		require.That(t, workerExampleText(row.Hint) == "verify make test", row.Hint)
		require.That(t, workerExampleText(row.Meta) == "normal · 12 turns · ↑20K ↓1K", row.Meta)
		require.That(t, row.Open != nil && row.Open.Task == i && row.Open.Intro == nil && row.Timer != nil, row)
	}
	require.That(t, full != nil && len(full.Detail) > 0, "lost long batch detail")
	card := *full
	card.Detail = nil
	require.That(t, string(marshal(card)) == encoded, "full and lazy card differ")
	detail := workerExampleTasks(t, full)
	require.That(t, len(detail) == 5 && len(marshal(full.Detail)) <= 64<<10, "detail budget")
	for i, task := range detail {
		require.That(t, task.Open != nil && task.Open.Task == i, "missing task action")
		workerExampleContains(t, task.Open.Intro, objective, context, paths[len(paths)-1])
		workerExampleContains(t, task.Blocks, summary, fmt.Sprintf("Task %d checked", i), "make test")
	}
}

// A running batch can exceed the window and the detail budget while its card
// still fits. The deferred marker keeps the compact card and tool identity.
func TestWorkerExampleDeferredRunningCard(t *testing.T) {
	h := newHandle(&Server{}, "", "/fixture")
	h.extensions.display.registry = workerUsageServer(t).plugins.toolViews()
	objective := strings.Repeat("Long objective text. ", 1<<10)
	var tasks []map[string]any
	for i := range 4 {
		tasks = append(tasks, map[string]any{"index": i, "mode": "executor", "title": fmt.Sprintf("Task %d", i),
			"objective": objective, "status": "running", "startedAt": 1000, "usage": map[string]int{"turns": 1}})
	}
	item := view.Item{ID: "item-1", Role: "tool", ToolID: "call_worker_1", ToolName: "worker", Running: true,
		Details: marshal(map[string]any{"kind": "worker-ui", "status": "running", "startedAt": 1000, "snapshotAt": 2000, "tasks": tasks})}
	h.snapshot = proto.Snapshot{Revision: 1, Items: []view.Item{item}}
	compact := h.toolDisplay(item, true)
	full := h.toolDisplay(item, false)
	rows := workerExampleTasks(t, full)
	require.That(t, compact != nil && len(objective)*len(tasks) > 64<<10 && len(marshal(full.Detail)) <= 64<<10)
	require.That(t, len(rows) == len(tasks) && rows[3].Open.Task == 3 && len(rows[0].Open.Intro) > 0, "lost task index or child entry")
	w := &transcriptWindow{budget: defaultHistoryBytes, toolDisplay: true, lazyToolDetails: true}
	marker, n := h.windowItem(0, w.budget, w)
	require.That(t, n+2 <= w.budget && n == len(marshal(marker)) && marker.DeferredBytes == h.itemSize(0)+toolDisplayBytes(full), marker.DeferredBytes)
	require.That(t, marker.ID == item.ID && marker.Running && marker.ToolID == item.ToolID && marker.ToolName == item.ToolName, marker)
	require.That(t, marker.Display != nil && string(marshal(marker.Display)) == string(marshal(compact)) && marker.Display.Detail == nil, "lost compact card")
	require.That(t, len(marker.Display.Blocks[0].Rows) == 4 && marker.Display.Blocks[0].Rows[3].Open.Task == 3, marker.Display)
	require.That(t, marker.Text == "" && marker.Details == nil && marker.Arguments == nil, "payload leaked into marker")
	var encoded []byte
	for {
		chunk, err := h.readItemChunk(w, proto.SessionItemChunkParams{Revision: 1, Offset: len(encoded)})
		require.NoError(t, err)
		encoded = append(encoded, chunk.Data...)
		if chunk.Done {
			break
		}
	}
	item.Display = full
	require.That(t, len(encoded) == marker.DeferredBytes && string(encoded) == string(marshal(item)), "chunks differ from full item with task index")
	require.That(t, h.snapshot.Items[0].Display == nil, "native item modified")
}

func TestWorkerExampleBrokenRecordingsFitCardBudget(t *testing.T) {
	r := workerUsageServer(t).plugins.toolViews()
	// The five /mogu-worker-broken rows must fit the card with their child
	// actions. Missing recordings still need a complete task brief and report.
	var tasks []string
	for i, title := range []string{"Missing recording", "Incomplete recording", "No recording", "Invalid recording", "Slow recording"} {
		ref := fmt.Sprintf(`,"transcript":{"version":1,"id":"00000000-0000-4000-8000-%012d"}`, i+3)
		if i == 2 {
			ref = ""
		}
		tasks = append(tasks, fmt.Sprintf(`{"index":%d,"title":%q,"objective":%q,"status":"completed","mode":"implement",
			"modelId":"test/fixture-worker","sessionMode":"fork","requestedPreset":"normal","startedAt":%d,"finishedAt":2000,
			"usage":{"input":1,"output":1,"turns":1},"activities":[],"result":{"status":"completed","summary":[%q]}%s}`,
			i, title, title+" objective", 1000+i, title, ref))
	}
	item := view.Item{ToolName: "worker", Details: json.RawMessage(`{"kind":"worker-ui","batchId":"fixture-batch","status":"completed",
		"startedAt":1000,"snapshotAt":2000,"total":5,"completed":5,"tasks":[` + strings.Join(tasks, ",") + `]}`)}
	d := r.Display("pi", item)
	require.That(t, d != nil && len(d.Blocks[0].Rows) == 5, "broken recording batch exceeded projection budgets")
	require.That(t, d.Timer != nil && d.Timer.FinishedAt == 2000, d.Timer)
	detail := workerExampleTasks(t, d)
	for i, row := range d.Blocks[0].Rows {
		require.That(t, row.Open != nil && row.Open.Task == i && row.Open.Intro == nil, row)
		require.That(t, detail[i].Open != nil && detail[i].Open.Task == i, detail[i])
		title := row.Spans[0].Text
		workerExampleContains(t, detail[i].Open.Intro, title+" objective")
		workerExampleContains(t, detail[i].Blocks, "Report", title)
	}
	_, children := r.Children("pi", item.ToolName, item.Details)
	require.That(t, len(children) == 5 && children[2].Ref == nil && children[4].Ref != nil, children)
}

// A lean running snapshot drops each task's objective to an empty string,
// omits results and the payload, and keeps at most the latest activity. Cards
// and recording targets stay intact without inventing a task brief.
func TestWorkerExampleLeanRunningSnapshot(t *testing.T) {
	r := workerUsageServer(t).plugins.toolViews()
	details := `{"kind":"worker-ui","batchId":"lean","limit":2,"startedAt":1000,"snapshotAt":9000,
		"total":2,"completed":1,"tasks":[
		{"index":0,"mode":"executor","title":"Fix parser","objective":"","status":"completed","requestedPreset":"normal",
		 "resolvedPreset":"deep","modelId":"test/lean-worker","attempt":1,"startedAt":1000,"finishedAt":4000,
		 "usage":{"input":40,"lastInput":1500,"output":700,"turns":3},
		 "activities":[{"id":"a9","type":"tool","status":"completed","label":"bash","detail":"make test","at":3900}],
		 "transcript":{"version":1,"id":"00000000-0000-4000-8000-00000000000a"}},
		{"index":1,"mode":"review","title":"Review parser","objective":"","status":"running","requestedPreset":"normal",
		 "modelId":"test/lean-worker","attempt":1,"startedAt":2000,"usage":{"input":10,"lastInput":2600,"output":300,"turns":1},
		 "activities":[],"transcript":{"version":1,"id":"00000000-0000-4000-8000-00000000000b"}}]}`
	item := view.Item{ToolName: "worker", Role: "tool", Running: true, Details: json.RawMessage(details)}
	d := r.Display("pi", item)
	require.That(t, d != nil && workerExampleText(d.Title) == "1 executor 1 review" && len(d.Badge) == 0, d)
	require.That(t, d.Timer != nil && d.Timer.StartedAt == 1000 && d.Timer.FinishedAt == 9000, d.Timer)
	require.That(t, len(d.Blocks) == 1 && len(d.Blocks[0].Rows) == 2, d.Blocks)
	rows := d.Blocks[0].Rows
	done, live := rows[0], rows[1]
	require.That(t, done.Spans[0].Text == "Fix parser" && done.Timer != nil && done.Timer.FinishedAt == 4000, done)
	workerExampleMarker(t, done, "✓", "success", "completed")
	require.That(t, workerExampleText(done.Hint) == "bash make test", done.Hint)
	require.That(t, workerExampleText(done.Meta) == "deep · 3 turns · ↑2K ↓1K", done.Meta)
	require.That(t, live.Spans[0].Text == "Review parser" && live.Timer != nil && live.Timer.FinishedAt == 9000, live)
	workerExampleMarker(t, live, "[loading]", "accent", "running")
	require.That(t, len(live.Hint) == 0 && workerExampleText(live.Meta) == "normal · 1 turns · ↑3K ↓<1K", live)
	workerExampleSingleLine(t, rows, "objective", "Report")
	for i, row := range rows {
		require.That(t, row.Open != nil && row.Open.Kind == "subsession" && row.Open.Task == i && row.Open.Intro == nil, row.Open)
	}

	list := workerExampleTasks(t, d)
	require.That(t, len(list) == 2, list)
	for i, task := range list {
		require.That(t, task.Open.Task == i && workerExampleText(task.Spans) == rows[i].Spans[0].Text, task)
		// An empty objective must not become a blank or substituted brief.
		require.That(t, task.Open.Kind == "subsession" && task.Open.Intro == nil, task.Open)
		encoded := string(marshal(task))
		for _, hidden := range []string{"Report", "Error", "objective", "00000000-0000-4000"} {
			require.Thatf(t, !strings.Contains(encoded, hidden), "task %d shows %q: %s", i, hidden, encoded)
		}
	}
	workerExampleContains(t, list[0].Blocks, "bash", "make test")
	require.That(t, len(list[1].Blocks) == 0, list[1].Blocks)
	require.That(t, !strings.Contains(string(marshal(d)), "worker.transcript"), "display leaked transcript RPC")

	rpc, children := r.Children("pi", item.ToolName, item.Details)
	require.That(t, rpc == "worker.transcript" && len(children) == 2, children)
	for i, child := range children {
		var ref struct {
			Version int    `json:"version"`
			ID      string `json:"id"`
		}
		require.NoError(t, json.Unmarshal(child.Ref, &ref))
		require.That(t, child.Index == i && child.Model == "test/lean-worker" && child.Active == (i == 1), child)
		require.That(t, ref.Version == 1 && ref.ID == fmt.Sprintf("00000000-0000-4000-8000-00000000000%c", 'a'+i), ref)
	}
	liveUsage, final := r.Usage("pi", item.ToolName, "call", item.Details)
	require.That(t, len(liveUsage) == 2 && liveUsage[1] == toolview.Live{ID: "lean:1", Input: 2600, Output: 300, Turns: 1}, liveUsage)
	require.That(t, len(final) == 1 && final[0].ID == "lean:0" && final[0].Turns == 3 && final[0].At == 4000, final)
	require.That(t, string(item.Details) == details, "native item modified")
}
