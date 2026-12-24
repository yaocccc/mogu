package toolview

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/view"
)

const benchWorkerTemplate = `{
  "driver":["pi","codex"], "tool":"worker", "expanded":true,
  "when":{"path":"details.kind","eq":"worker-ui"},
  "card":{
    "title":["Worker · ",{"count":"details.tasks","where":{"path":".status","eq":"completed"}},"/",{"count":"details.tasks"}],
    "badge":{"path":"details.status","map":{
      "queued":{"text":"Queued","tone":"muted"},"running":{"text":"In progress","tone":"accent","bold":true},
      "completed":{"text":"Completed","tone":"success"},"failed":{"text":"Failed","tone":"danger"}}},
    "blocks":[
      {"kind":"line","when":{"path":"details.finishedAt","exists":true},"spans":{"elapsed":{"from":"details.startedAt","to":"details.finishedAt"}}},
      {"kind":"line","when":{"any":[{"path":"details.snapshotAt","exists":true},{"path":"details.status","eq":"running"}]},
        "spans":{"elapsed":{"from":"details.startedAt","to":"details.snapshotAt"}}},
      {"kind":"list","each":"details.tasks","max_rows":8,"row":{
        "spans":[{"path":".status","map":{
          "completed":{"text":"✓","tone":"success"},"running":{"text":"⋯","tone":"accent"},"queued":{"text":"○","tone":"muted"},
          "failed":{"text":"✗","tone":"danger"}}},
          " ",{"first":[{"path":".title"},{"path":".objective"}]}],
        "meta":[{"first":[{"path":".resolvedPreset"},{"path":".requestedPreset"},{"path":".preset"}],"italic":true},
          "  ",{"path":".usage.turns","default":"–"},{"path":".usage.turns","map":{"1":" turn"},"default":" turns"},
          "  ↑",{"path":".usage.lastInput","format":"tokens","default":"–"},
          " ↓",{"path":".usage.output","format":"tokens","default":"–"}],
        "hint":{"last":".activities","select":".detail","format":"preview"},
        "blocks":[
          {"kind":"line","when":{"path":".finishedAt","exists":true},"spans":{"elapsed":{"from":".startedAt","to":".finishedAt"}}}],
        "key":".index","on":{"click":{"view":"task","label":"Inspect task"}}
      }}]
  },
  "views":{"task":{"each":"details.tasks","key":".index","title":{"first":[{"path":".title"},{"path":".objective"}]},
    "blocks":[{"kind":"field","label":"Batch","value":{"path":"details.batchId","code":true}},
      {"kind":"markdown","value":{"path":".objective"}},
      {"kind":"section","when":{"path":".result.summary","exists":true},"title":"Result","collapsed":true,
        "blocks":[{"kind":"markdown","value":{"path":".result.summary"}}]}]
  }}
}`

func benchWorkerPayload(nTasks, activitiesPerTask int) []byte {
	var b strings.Builder
	b.WriteString(`{"kind":"worker-ui","status":"running","startedAt":1700000000000,"snapshotAt":1700000010000,"batchId":"batch-01","tasks":[`)
	for i := range nTasks {
		if i > 0 {
			b.WriteByte(',')
		}
		status := "running"
		if i%2 == 0 {
			status = "completed"
		}
		fmt.Fprintf(&b, `{"index":%d,"title":"Task %d: inspect module","objective":"Review changes in package %d","status":%q,"preset":"normal","startedAt":1700000000000,"finishedAt":1700000005000,"usage":{"turns":3,"lastInput":2400,"output":650,"totalTokens":12400},"result":{"summary":"All checks passed for task %d"},"activities":[`, i, i, i, status, i)
		for j := range activitiesPerTask {
			if j > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, `{"id":"act-%d-%d","kind":"tool","detail":"Running check %d on target file"}`, i, j, j)
		}
		b.WriteString(`]}`)
	}
	b.WriteString(`]}`)
	return []byte(b.String())
}

func BenchmarkParse(b *testing.B) {
	small := benchWorkerPayload(4, 3)
	large := benchWorkerPayload(16, 12)
	b.Run("small", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(small)))
		for b.Loop() {
			n, err := parse(small, maxInput, 65536)
			if err != nil || n == nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("large", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(large)))
		for b.Loop() {
			n, err := parse(large, maxInput, 65536)
			if err != nil || n == nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkDisplayFor(b *testing.B) {
	tpl, err := Compile("tools", []byte(benchWorkerTemplate))
	if err != nil {
		b.Fatal(err)
	}
	outputTpl, err := Compile("tools", []byte(`{"driver":["pi"],"tool":"inspect","card":{"blocks":[{"kind":"output"}]}}`))
	if err != nil {
		b.Fatal(err)
	}
	r := WithDefaults(tpl, outputTpl)
	scope := Scope{Session: "session-bench"}

	hitItem := view.Item{
		ID:       "call-1",
		Role:     "tool",
		ToolName: "functions.worker",
		Details:  json.RawMessage(benchWorkerPayload(8, 6)),
	}
	missItem := view.Item{
		ID:       "call-2",
		Role:     "tool",
		ToolName: "functions.bash",
	}
	oversizedItem := view.Item{
		ID:       "call-3",
		Role:     "tool",
		ToolName: "inspect",
		Text:     strings.Repeat("<", 1500), // JSON escaping expands >8KiB, fails fits()
	}

	b.Run("hit", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if d := r.DisplayFor("pi", hitItem, scope); d == nil {
				b.Fatal("expected display")
			}
		}
	})
	b.Run("miss", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if d := r.DisplayFor("pi", missItem, scope); d != nil {
				b.Fatal("unexpected display")
			}
		}
	})
	b.Run("oversized_fits_reject", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if d := r.DisplayFor("pi", oversizedItem, scope); d != nil {
				b.Fatal("expected rejection")
			}
		}
	})
}
