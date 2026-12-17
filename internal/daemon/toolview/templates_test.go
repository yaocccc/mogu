package toolview_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/view"
)

func compile(t *testing.T, plugin, raw string) *toolview.Template {
	t.Helper()
	tpl, err := toolview.Compile(plugin, []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return tpl
}

// Timer-only lines set the first valid timer in card/row scope without adding
// visible text. Prefer the actual finish, then the captured Pi snapshot. Only
// a running item without either timestamp should use the client's live clock.
const workerView = `{
  "driver":["pi","codex"], "tool":"worker", "expanded":true,
  "when":{"path":"details.kind","eq":"worker-ui"},
  "card":{
    "title":["Worker · ",{"count":"details.tasks","where":{"path":".status","eq":"completed"}},"/",{"count":"details.tasks"}],
    "badge":{"path":"details.status","map":{
      "queued":{"text":"Queued","tone":"muted"},"running":{"text":"In progress","tone":"accent","bold":true},
      "completed":{"text":"Completed","tone":"success"},"failed":{"text":"Failed","tone":"danger"},
      "blocked":{"text":"Blocked","tone":"warning"},"cancelled":{"text":"Cancelled","tone":"muted"},
      "cancelling":"Cancelling","retrying":"Retrying"}},
    "blocks":[
      {"kind":"line","when":{"path":"details.finishedAt","exists":true},"spans":{"elapsed":{"from":"details.startedAt","to":"details.finishedAt"}}},
      {"kind":"line","when":{"any":[{"path":"details.snapshotAt","exists":true},{"path":"details.status","eq":"running"}]},
        "spans":{"elapsed":{"from":"details.startedAt","to":"details.snapshotAt"}}},
      {"kind":"list","each":"details.tasks","max_rows":2,"row":{
      "spans":[{"path":".status","map":{
        "completed":{"text":"✓","tone":"success"},"running":{"text":"⋯","tone":"accent"},"queued":{"text":"○","tone":"muted"},
        "failed":{"text":"✗","tone":"danger"},"blocked":{"text":"!","tone":"warning"},"cancelled":"■","cancelling":"⋯","retrying":"↻"}},
        " ",{"first":[{"path":".title"},{"path":".objective"}]}],
      "meta":[{"first":[{"path":".resolvedPreset"},{"path":".requestedPreset"},{"path":".preset"}],"italic":true},
        "  ",{"path":".usage.turns","default":"–"},{"path":".usage.turns","map":{"1":" turn"},"default":" turns"},
        "  ↑",{"path":".usage.lastInput","format":"tokens","default":"–"},
        " ↓",{"path":".usage.output","format":"tokens","default":"–"},"  ",{"path":".usage.totalTokens","format":"tokens"}],
      "blocks":[
        {"kind":"line","when":{"path":".finishedAt","exists":true},"spans":{"elapsed":{"from":".startedAt","to":".finishedAt"}}},
        {"kind":"line","when":{"any":[{"path":"details.snapshotAt","exists":true},{"path":".status","eq":"running"}]},
          "spans":{"elapsed":{"from":".startedAt","to":"details.snapshotAt"}}}],
      "open":{"subsession":{"ref":".transcript","index":".index","model":".modelId","active":{"path":".status","in":["queued","running","cancelling","retrying"]}}}
    }}]
  },
  "detail":[{"kind":"field","label":"Batch","value":{"path":"details.batchId","code":true}},
    {"kind":"list","each":"details.tasks","row":{
      "spans":[{"path":".status","map":{
        "completed":{"text":"✓","tone":"success"},"running":{"text":"⋯","tone":"accent"},"queued":{"text":"○","tone":"muted"},
        "failed":{"text":"✗","tone":"danger"},"blocked":{"text":"!","tone":"warning"},"cancelled":"■","cancelling":"⋯","retrying":"↻"}},
        " ",{"first":[{"path":".title"},{"path":".objective"}]}],
      "meta":[{"first":[{"path":".resolvedPreset"},{"path":".requestedPreset"},{"path":".preset"}],"italic":true},
        "  ",{"path":".usage.turns","default":"–"},{"path":".usage.turns","map":{"1":" turn"},"default":" turns"},
        "  ↑",{"path":".usage.lastInput","format":"tokens","default":"–"},
        " ↓",{"path":".usage.output","format":"tokens","default":"–"},"  ",{"path":".usage.totalTokens","format":"tokens"}],
      "open":{"subsession":{"ref":".transcript","index":".index","model":".modelId","active":{"path":".status","in":["queued","running"]}}},
      "blocks":[
        {"kind":"line","when":{"path":".finishedAt","exists":true},"spans":{"elapsed":{"from":".startedAt","to":".finishedAt"}}},
        {"kind":"line","when":{"any":[{"path":"details.snapshotAt","exists":true},{"path":".status","eq":"running"}]},
          "spans":{"elapsed":{"from":".startedAt","to":"details.snapshotAt"}}},
        {"kind":"markdown","value":{"path":".objective"}},
        {"kind":"section","when":{"path":".result.summary","exists":true},"title":"Result","collapsed":true,
          "blocks":[{"kind":"markdown","value":{"path":".result.summary"}},
            {"kind":"list","each":".result.summary","row":{"spans":{"path":"."}}}]}]
    }}],
  "subsession":{"rpc":"worker.transcript","intro":[{"kind":"markdown","value":{"path":".objective"}}]},
  "usage":{"each":"details.tasks","batch":["details.batchId","details.originToolCallId"],"index":".index",
    "live":{"input":".usage.lastInput","output":".usage.output","turns":".usage.turns"},
    "final":{"when":{"path":".status","in":["completed","failed","blocked","cancelled"]},
      "usage":[".result.execution.usage",".usage"],"model":[".result.execution.actual_model_id",".modelId"],"at":[".finishedAt","details.finishedAt"]}}
}`

const tasks = `{"kind":"worker-ui","status":"running","startedAt":1700000000000,"batchId":"batch","tasks":[
  {"index":7,"title":"Inspect","objective":"Read **contract**","status":"completed","modelId":"provider/small","preset":"research",
   "startedAt":1700000000010,"finishedAt":1700000003200,"transcript": {"id":"a","version":1},
   "usage":{"turns":2,"lastInput":700,"totalTokens":12400,"output":200},
   "result":{"summary":"All good","execution":{"actual_model_id":"provider/family/large","usage":{"turns":3,"input":1000,"cacheRead":123}}}},
  {"index":9,"objective":"Patch","status":"running","startedAt":1700000003300,"modelId":"provider/large","transcript":"invalid","usage":{"turns":1,"input":987,"output":-1}},
  {"objective":"Verify","status":"queued"}]}`

const stepsView = `{
 "driver":["codex","pi"],"tool":"track_steps",
 "when":{"all":[{"path":"details.plan","exists":true},{"any":[{"path":"details.task_status","eq":"active"},{"path":"arguments.reopen","eq":true},{"path":"arguments.plan","exists":true}]}]},
 "card":{"title":"Plan","blocks":[{"kind":"list","each":"details.plan","max_rows":2,"row":{
   "when":{"path":".status","ne":"deleted"},
   "spans":[{"path":".status","map":{"completed":{"text":"✓","tone":"success"},"in_progress":{"text":"→","tone":"accent"}},"default":{"text":"·","tone":"muted"}}," ",{"path":".goal"}]}}]},
 "detail":[{"kind":"heading","when":{"path":"arguments.progress.verification","exists":true},"text":{"text":"Verification","underline":true}},
   {"kind":"list","each":"arguments.progress.verification","row":{"spans":{"path":"."}}},
   {"kind":"list","each":"details.plan","row":{
     "when":{"path":".status","ne":"deleted"},
     "spans":[{"path":".status","map":{"completed":{"text":"✓","tone":"success"},"in_progress":{"text":"→","tone":"accent"}},"default":{"text":"·","tone":"muted"}}," ",{"path":".goal"}],
     "blocks":[{"kind":"field","label":"Status","value":{"path":".status","tone":"muted"}}]}},
   {"kind":"output"}]
}`

const searchView = `{
 "driver":["pi","codex"],"tool":"web_search",
 "card":{"title":["Results: ",{"path":"details.totalResults","bold":true}]},
 "detail":[{"kind":"field","label":"Search","value":{"path":"arguments.queries","format":"json"}},
   {"kind":"section","title":"Sources","blocks":[{"kind":"list","each":"details.queryProviders","row":{
      "spans":{"path":".query"},"blocks":[{"kind":"list","each":".providers","row":{"spans":{"path":".","tone":"accent"}}}]}}]},
   {"kind":"output","max_lines":2}]
}`

func TestToolViewWorker(t *testing.T) {
	tpl := compile(t, "tools", workerView)
	keys := tpl.Keys()
	if !reflect.DeepEqual(keys, []string{"pi:worker", "codex:worker"}) {
		t.Fatal(keys)
	}
	keys[0] = "pi:other"
	r := toolview.New(tpl, compile(t, "plans", stepsView), compile(t, "sources", searchView))
	item := view.Item{Role: "tool", ToolName: "functions.worker", Details: json.RawMessage(tasks)}
	d := r.Display("pi", item)
	if d == nil || d.Plugin != "tools" || !d.Expanded || d.Title[1].Text != "1" || d.Title[3].Text != "3" || d.Timer.StartedAt != 1700000000000 || !d.Badge[0].Bold || d.Badge[0].Tone != "accent" {
		t.Fatalf("header: %+v", d)
	}
	list := d.Blocks[0]
	a, b := list.Rows[0], list.Rows[1]
	if list.Omitted != 1 || a.Timer.FinishedAt != 1700000003200 || a.Spans[0].Tone != "success" || !a.Meta[0].Italic || a.Meta[0].Text != "research" || a.Meta[len(a.Meta)-1].Text != "12.4k" || b.Timer.FinishedAt != 0 || b.Spans[2].Text != "Patch" {
		t.Fatalf("rows: %+v", list)
	}
	if a.Open.Task != 7 || a.Open.Kind != "subsession" || a.Open.Intro != nil || d.Detail[1].Rows[0].Open.Intro[0].Text != "Read **contract**" || d.Detail[1].Rows[2].Open.Task != 2 {
		t.Fatalf("open: %+v", a.Open)
	}
	result := d.Detail[1].Rows[0].Blocks[1]
	if !result.Collapsed || result.Label != "Result" || result.Blocks[0].Text != "All good" || !d.Detail[0].Spans[0].Code || len(d.Detail[1].Rows[1].Blocks) != 1 {
		t.Fatalf("detail: %+v", d.Detail)
	}
	wire, _ := json.Marshal(d)
	if strings.Contains(string(wire), "transcript") || strings.Contains(string(wire), "version") {
		t.Fatalf("private descriptor leaked: %s", wire)
	}
	rpc, ch := r.Children("pi", item.ToolName, item.Details)
	if rpc != "worker.transcript" || len(ch) != 3 || ch[0].Index != 7 || ch[0].Active || ch[0].Model != "provider/small" || string(ch[0].Ref) != `{"id":"a","version":1}` || !ch[1].Active || string(ch[1].Ref) != `"invalid"` || ch[2].Index != 2 || ch[2].Ref != nil {
		t.Fatalf("%q %+v", rpc, ch)
	}
	if rpc, ch := r.Children("codex", item.ToolName, item.Details); rpc != "" || len(ch) != 0 {
		t.Fatalf("unexpected children: %q %+v", rpc, ch)
	}
	if c := r.Display("codex", item); c == nil || c.Blocks[0].Rows[0].Open != nil || c.Detail[1].Rows[1].Open != nil {
		t.Fatal("driver-specific opening")
	}
	item.ToolSummary = true
	if small := r.Display("pi", item); small == nil || small.Detail != nil || small.Blocks[0].Rows[0].Open.Intro != nil {
		t.Fatal("summary included detail")
	}
	if string(item.Details) != tasks {
		t.Fatal("native payload changed")
	}
}

func TestToolViewStepsAndSearch(t *testing.T) {
	r := toolview.New(compile(t, "tools", workerView), compile(t, "plans", stepsView), compile(t, "sources", searchView))
	plan := view.Item{ToolName: "functions.track_steps", Arguments: json.RawMessage(`{"progress":{"verification":["go test"]},"reopen":true}`), Details: json.RawMessage(`{"plan":[{"status":"deleted"},{"goal":"Read","status":"completed"},{"goal":"Patch","status":"next"},{"goal":"Test"}]}`)}
	search := view.Item{ToolName: "web_search", Arguments: json.RawMessage(`{"queries":["中文", "api"]}`), Details: json.RawMessage(`{"totalResults":5,"queryProviders":[{"query":"中文","providers":["exa","other"]}]}`), Text: "result\nsummary\nmore"}
	for _, driver := range []string{"pi", "codex"} {
		d := r.Display(driver, plan)
		if d == nil || d.Plugin != "plans" || d.Blocks[0].Omitted != 1 || d.Blocks[0].Rows[0].Spans[0].Text != "✓" || d.Blocks[0].Rows[1].Spans[0].Tone != "muted" || !d.Detail[0].Spans[0].Underline || d.Detail[1].Rows[0].Spans[0].Text != "go test" {
			t.Fatalf("plan: %+v", d)
		}
		d = r.Display(driver, search)
		if d == nil || d.Title[1].Text != "5" || d.Detail[0].Spans[0].Text != `["中文","api"]` || d.Detail[1].Blocks[0].Rows[0].Blocks[0].Rows[1].Spans[0].Text != "other" || d.Detail[2].Text != "result\nsummary" || d.Detail[2].Omitted != 1 {
			t.Fatalf("search: %+v", d)
		}
	}
}

func fixtureText(spans []view.PluginSpan) string {
	var s strings.Builder
	for _, span := range spans {
		s.WriteString(span.Text)
	}
	return strings.TrimSpace(s.String())
}

func TestToolViewWorkerSnapshots(t *testing.T) {
	// Display fields from tests/fake_rpc.py /mogu-worker. These are relative
	// timestamps; the final batch has snapshotAt but no finishedAt.
	const running = `{"kind":"worker-ui","batchId":"fixture-batch","status":"running","startedAt":1000,"snapshotAt":3000,"tasks":[
	  {"index":0,"title":"Port worker cards","requestedPreset":"normal","status":"running","startedAt":1000,"usage":{"lastInput":2400,"output":650,"turns":2}},
	  {"index":1,"title":"Verify inspector","requestedPreset":"fast","status":"queued","startedAt":1001,"usage":{"lastInput":0,"output":0,"turns":0}}]}`
	const finished = `{"kind":"worker-ui","batchId":"fixture-batch","status":"completed","startedAt":1000,"snapshotAt":6000,"tasks":[
	  {"index":0,"title":"Port worker cards","objective":"Port worker cards objective","requestedPreset":"normal","status":"completed","startedAt":1000,"finishedAt":5000,
	   "usage":{"input":30,"lastInput":3000,"output":900,"turns":3},"result":{"status":"completed","summary":["WORKER_TASK_ONE_DONE"]}},
	  {"index":1,"title":"Verify inspector","objective":"Verify inspector objective","requestedPreset":"fast","status":"completed","startedAt":1001,"finishedAt":6000,
	   "usage":{"input":15,"lastInput":800,"output":120,"turns":1},"result":{"status":"completed","summary":["WORKER_TASK_TWO_DONE"]}}]}`
	r := toolview.New(compile(t, "tools", workerView))
	item := view.Item{ToolName: "worker", Details: json.RawMessage(running)}
	d := r.Display("pi", item)
	if d == nil || d.Timer == nil || d.Timer.FinishedAt != 3000 || len(d.Blocks) != 1 || len(d.Blocks[0].Rows) != 2 {
		t.Fatalf("running: %+v", d)
	}
	rows := d.Blocks[0].Rows
	if rows[0].Timer == nil || rows[1].Timer == nil || rows[0].Timer.FinishedAt != 3000 || fixtureText(rows[0].Meta) != "normal  2 turns  ↑2.4k ↓650" ||
		rows[1].Timer.FinishedAt != 3000 || fixtureText(rows[1].Spans) != "○ Verify inspector" || fixtureText(rows[1].Meta) != "fast  0 turns  ↑0 ↓0" {
		t.Fatalf("running rows: %+v", rows)
	}

	item.Details = json.RawMessage(finished)
	d = r.Display("pi", item)
	if d == nil || fixtureText(d.Title) != "Worker · 2/2" || fixtureText(d.Badge) != "Completed" || d.Badge[0].Tone != "success" ||
		d.Timer == nil || d.Timer.StartedAt != 1000 || d.Timer.FinishedAt != 6000 ||
		len(d.Blocks) != 1 || len(d.Blocks[0].Rows) != 2 || len(d.Detail) != 2 || len(d.Detail[1].Rows) != 2 {
		t.Fatalf("completed: %+v", d)
	}
	for i, want := range []struct {
		meta, summary string
		finishedAt    int64
	}{
		{"normal  3 turns  ↑3.0k ↓900", "WORKER_TASK_ONE_DONE", 5000},
		{"fast  1 turn  ↑800 ↓120", "WORKER_TASK_TWO_DONE", 6000},
	} {
		row := d.Detail[1].Rows[i]
		card := d.Blocks[0].Rows[i]
		if card.Timer == nil || row.Timer == nil || card.Timer.FinishedAt != want.finishedAt || *row.Timer != *card.Timer ||
			!reflect.DeepEqual(row.Meta, card.Meta) || fixtureText(row.Meta) != want.meta || len(row.Blocks) != 2 {
			t.Fatalf("task %d: %+v / %+v", i, card, row)
		}
		result := row.Blocks[1]
		if result.Label != "Result" || len(result.Blocks) != 1 || result.Blocks[0].Kind != "list" ||
			len(result.Blocks[0].Rows) != 1 || fixtureText(result.Blocks[0].Rows[0].Spans) != want.summary {
			t.Fatalf("task %d summary: %+v", i, result)
		}
	}
	item.ToolSummary = true
	if small := r.Display("pi", item); small == nil || small.Detail != nil ||
		!reflect.DeepEqual(small.Timer, d.Timer) || !reflect.DeepEqual(small.Blocks[0].Rows[0].Timer, d.Blocks[0].Rows[0].Timer) {
		t.Fatalf("completed summary: %+v", small)
	}
}

func TestToolViewWorkerTerminalTimers(t *testing.T) {
	r := toolview.New(compile(t, "tools", workerView))
	for _, status := range []string{"completed", "failed", "blocked", "cancelled"} {
		item := view.Item{ToolName: "worker", Details: json.RawMessage(`{"kind":"worker-ui","status":"` + status + `","startedAt":1000,"tasks":[{"status":"` + status + `","startedAt":1000}]}`)}
		d := r.Display("pi", item)
		if d == nil || !strings.EqualFold(fixtureText(d.Badge), status) || d.Timer != nil || d.Blocks[0].Rows[0].Timer != nil {
			t.Fatalf("terminal without a known end: %+v", d)
		}
	}
	item := view.Item{ToolName: "worker", Details: json.RawMessage(`{"kind":"worker-ui","status":"completed","startedAt":1000,"finishedAt":4000,"snapshotAt":6000}`)}
	if d := r.Display("pi", item); d == nil || d.Timer == nil || d.Timer.FinishedAt != 4000 {
		t.Fatalf("explicit batch finish: %+v", d)
	}
}

func TestToolViewStepsSnapshot(t *testing.T) {
	// A plugin view (not a host default): the same plan in arguments and details, no reopen or task_status.
	plan := json.RawMessage(`{"plan":[
	  {"id":"p1","goal":"Read the fixture files","status":"completed"},
	  {"id":"p2","goal":"Port the sidebar renderer and keep every geometry rule identical to the original implementation","status":"in_progress"},
	  {"id":"p3","goal":"Verify with screenshots","status":"pending"}]}`)
	r := toolview.New(compile(t, "plans", stepsView))
	d := r.Display("pi", view.Item{ToolName: "track_steps", Arguments: plan, Details: plan, Text: "Plan updated"})
	if d == nil || len(d.Blocks) != 1 || len(d.Blocks[0].Rows) != 2 || d.Blocks[0].Omitted != 1 ||
		len(d.Detail) != 2 || len(d.Detail[0].Rows) != 3 || d.Detail[1].Kind != "output" || d.Detail[1].Text != "Plan updated" {
		t.Fatalf("plan snapshot: %+v", d)
	}
	for i, want := range []struct{ text, status string }{
		{"✓ Read the fixture files", "completed"},
		{"→ Port the sidebar renderer and keep every geometry rule identical to the original implementation", "in_progress"},
		{"· Verify with screenshots", "pending"},
	} {
		row := d.Detail[0].Rows[i]
		if fixtureText(row.Spans) != want.text || len(row.Blocks) != 1 || row.Blocks[0].Label != "Status" || fixtureText(row.Blocks[0].Spans) != want.status ||
			i < 2 && !reflect.DeepEqual(row.Spans, d.Blocks[0].Rows[i].Spans) {
			t.Fatalf("plan row %d: %+v", i, row)
		}
	}
}

func TestToolViewUsage(t *testing.T) {
	r := toolview.New(compile(t, "tools", workerView))
	live, final := r.Usage("pi", "a.worker", "call", json.RawMessage(tasks))
	want := []toolview.Live{{ID: "batch:7", Input: 700, Output: 200, Turns: 2}, {ID: "batch:9", Turns: 1}, {ID: "batch:0"}}
	if !reflect.DeepEqual(live, want) || len(final) != 1 || final[0].ID != "batch:7" || final[0].Turns != 3 || final[0].At != 1700000003200 || final[0].Model != "family/large" || string(final[0].Usage) != `{"turns":3,"input":1000,"cacheRead":123}` {
		t.Fatalf("%+v %+v", live, final)
	}
	data := `{"kind":"worker-ui","originToolCallId":"origin","finishedAt":123,"tasks":[
  {"index":1,"status":"failed","modelId":"p/m","usage":{"turns":1}},
  {"index":2,"status":"blocked","usage":{"turns":0,"input":0}},
  {"index":3,"status":"cancelled","usage":{"turns":0,"cacheWrite":4},"result":{"execution":{"usage":null}}},
  {"index":4,"status":"completed","usage":{"turns":5},"result":{"execution":{"usage":{"turns":-1}}}},
  {"index":5,"status":"completed","result":{"execution":{"usage":{"turns":0}}}},
  {"index":-1,"status":"completed","usage":{"turns":3}},
  {"status":"completed","usage":{"turns":1}}]}`
	_, final = r.Usage("codex", "worker", "call", json.RawMessage(data))
	if len(final) != 3 || final[0].ID != "origin:1" || final[0].Model != "m" || final[0].At != 123 || final[1].ID != "origin:3" || final[2].ID != "origin:5" {
		t.Fatalf("fallbacks %+v", final)
	}
	data = strings.Replace(data, `"finishedAt":123,`, "", 1)
	if _, f := r.Usage("pi", "worker", "call", json.RawMessage(data)); len(f) != 0 {
		t.Fatal("resumed report with no stable time", f)
	}
	data = strings.Replace(data, `"originToolCallId":"origin",`, "", 1)
	if _, f := r.Usage("pi", "worker", "call", json.RawMessage(data)); len(f) != 3 || f[0].ID != "call:1" || f[0].At != 0 {
		t.Fatal("missing entry time fallback", f)
	}
	if l, f := r.Usage("pi", "worker", "", json.RawMessage(data)); len(l)+len(f) != 0 {
		t.Fatal("missing identity")
	}
}
