package toolview_test

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/view"
)

func TestExtractionRejectsArgumentPaths(t *testing.T) {
	const guard = `"when":{"all":[{"any":[{"path":"details.enabled","eq":"arguments.literal"}]}]}`
	const usage = `{"driver":["pi"],"tool":"audit",` + guard + `,"each":"details.jobs","index":".slot","batch":["details.batch","details.fallback"],
		"live":{"input":".input","output":".output","turns":".turns"},
		"final":{"when":{"any":[{"path":".done","eq":true}]},"usage":[".stats",".fallback"],"model":".model","at":".at"}}`
	const children = `{"driver":["pi"],"tool":"audit",` + guard + `,"rpc":"audit.transcript","each":"details.jobs","ref":".record","index":".slot","model":".engine","active":{"all":[{"path":".busy","eq":true}]}}`
	for _, tc := range []struct {
		name, raw, paths string
	}{
		{"usage", usage, "details.enabled details.jobs .slot details.fallback .input .output .turns .done .stats .fallback .model .at"},
		{"child", children, "details.enabled details.jobs .record .slot .engine .busy"},
	} {
		compileRule := toolview.CompileUsage
		if tc.name == "child" {
			compileRule = toolview.CompileTranscript
		}
		if _, err := compileRule("example", []byte(tc.raw)); err != nil {
			t.Fatal(err)
		}
		for _, path := range strings.Fields(tc.paths) {
			raw := strings.Replace(tc.raw, `"`+path+`"`, `"arguments.x"`, 1)
			if _, err := compileRule("example", []byte(raw)); err == nil {
				t.Errorf("accepted arguments in %s path %s", tc.name, path)
			}
		}
	}
}

func TestExtractionAllowsDisplayArguments(t *testing.T) {
	raw := strings.Replace(auditRecord, `"rpc":`, `"intro":[{"kind":"text","value":{"path":"arguments.title"}}],"rpc":`, 1)
	card := strings.Replace(auditCard, `"blocks":[`, `"blocks":[{"kind":"list","each":"arguments.other","row":{"spans":{"path":"."}}},`, 1)
	r := toolview.New(compile(t, "example", card), transcript(t, "example", raw))
	item := view.Item{ID: "i", ToolName: "audit", Arguments: []byte(`{"title":"job","other":["note"]}`), Details: []byte(`{"jobs":[{"slot":0,"ref":` + descriptor + `}]}`)}
	d := r.Display("pi", item)
	_, o := inspect(t, r, "pi", item, d.Blocks[1].Rows[0].Action)
	if o == nil || o.Intro[0].Spans[0].Text != "job" || d.Blocks[0].Rows[0].Spans[0].Text != "note" {
		t.Fatal("missing display or intro")
	}
	if _, ch := r.Children("pi", "audit", item.Details); len(ch) != 1 || string(ch[0].Ref) != descriptor {
		t.Fatalf("children: %+v", ch)
	}
}
