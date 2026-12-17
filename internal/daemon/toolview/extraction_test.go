package toolview_test

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/view"
)

func TestExtractionRejectsArgumentPaths(t *testing.T) {
	const guard = `"when":{"all":[{"any":[{"path":"details.enabled","eq":"arguments.literal"}]}]}`
	const usage = `{"driver":["pi"],"tool":"audit",` + guard + `,"card":{"title":"x"},
		"usage":{"each":"details.jobs","index":".slot","batch":["details.batch","details.fallback"],
		"live":{"input":".input","output":".output","turns":".turns"},
		"final":{"when":{"any":[{"path":".done","eq":true}]},"usage":[".stats",".fallback"],"model":".model","at":".at"}}}`
	const children = `{"driver":["pi"],"tool":"audit",` + guard + `,"subsession":{"rpc":"audit.transcript"},
		"card":{"blocks":[{"kind":"section","title":"jobs","when":{"path":"details.show","exists":true},
		"blocks":[{"kind":"list","each":"details.groups","when":{"path":"details.outer","eq":true},
		"row":{"when":{"path":".visible","eq":true},"blocks":[{"kind":"list","each":".jobs",
		"when":{"path":".expand","eq":true},"row":{"when":{"path":".ready","eq":true},
		"open":{"subsession":{"ref":".record","index":".slot","model":".engine","active":{"all":[{"path":".busy","eq":true}]}}}}}]}}]}]}}`
	for _, tc := range []struct {
		name, raw, paths string
	}{
		{"usage", usage, "details.enabled details.jobs .slot details.fallback .input .output .turns .done .stats .fallback .model .at"},
		{"child", children, "details.enabled details.show details.groups details.outer .visible .jobs .expand .ready .record .slot .engine .busy"},
	} {
		compile(t, "example", tc.raw)
		for _, path := range strings.Fields(tc.paths) {
			raw := strings.Replace(tc.raw, `"`+path+`"`, `"arguments.x"`, 1)
			if _, err := toolview.Compile("example", []byte(raw)); err == nil {
				t.Errorf("accepted arguments in %s path %s", tc.name, path)
			}
		}
	}
}

func TestExtractionAllowsDisplayArguments(t *testing.T) {
	r := toolview.New(compile(t, "example", `{"driver":["pi"],"tool":"audit",
		"subsession":{"rpc":"audit.transcript","intro":[{"kind":"text","value":{"path":"arguments.title"}}]},
		"detail":[{"kind":"list","each":"arguments.other","row":{"spans":{"path":"."}}},
		{"kind":"list","each":"details.jobs","row":{"spans":{"path":"arguments.title"},"open":{"subsession":{"ref":".record"}},
		"blocks":[{"kind":"line","when":{"path":"arguments.title","exists":true},"spans":"extra"}]}}]}`))
	item := view.Item{ToolName: "audit", Arguments: []byte(`{"title":"job","other":["note"]}`), Details: []byte(`{"jobs":[{"record":"r"}]}`)}
	d := r.Display("pi", item)
	if d == nil || len(d.Detail) != 2 || d.Detail[1].Rows[0].Open.Intro[0].Spans[0].Text != "job" {
		t.Fatalf("missing display or intro: %+v", d)
	}
	if _, ch := r.Children("pi", "audit", item.Details); len(ch) != 1 || string(ch[0].Ref) != `"r"` {
		t.Fatalf("children: %+v", ch)
	}
}
