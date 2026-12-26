package toolview_test

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/view"
)

func TestExtractionRejectsArgumentPaths(t *testing.T) {
	t.Parallel()
	const guard = `"when":{"all":[{"any":[{"path":"details.enabled","eq":"arguments.literal"}]}]}`
	const usage = `{"driver":["pi"],"tool":"audit",` + guard + `,"each":"details.jobs","index":".slot","batch":["details.batch","details.fallback"],
		"live":{"input":".input","output":".output","turns":".turns"},
		"final":{"when":{"any":[{"path":".done","eq":true}]},"usage":[".stats",".fallback"],"model":".model","at":".at"}}`
	if _, err := toolview.CompileUsage("example", []byte(usage)); err != nil {
		t.Fatal(err)
	}
	for _, path := range strings.Fields("details.enabled details.jobs .slot details.fallback .input .output .turns .done .stats .fallback .model .at") {
		raw := strings.Replace(usage, `"`+path+`"`, `"arguments.x"`, 1)
		if _, err := toolview.CompileUsage("example", []byte(raw)); err == nil {
			t.Errorf("accepted arguments in usage path %s", path)
		}
	}
}

func TestExtractionAllowsDisplayArguments(t *testing.T) {
	t.Parallel()
	card := strings.Replace(auditCard, `"blocks":[`, `"blocks":[{"kind":"list","each":"arguments.other","row":{"spans":{"path":"."}}},`, 1)
	card = strings.Replace(card, `{"kind":"text","value":{"path":".report"}}`, `{"kind":"text","value":{"path":"arguments.title"}}`, 1)
	r := toolview.New(compile(t, "example", card))
	item := view.Item{ID: "i", ToolName: "audit", Arguments: []byte(`{"title":"job","other":["note"]}`), Details: []byte(`{"jobs":[{"slot":0,"title":"t"}]}`)}
	d := r.Display("pi", item)
	blocks := inspect(t, r, "pi", item, d.Blocks[1].Rows[0].Action)
	if blocks[0].Spans[0].Text != "job" || d.Blocks[0].Rows[0].Spans[0].Text != "note" {
		t.Fatal("missing display or view arguments")
	}
}
