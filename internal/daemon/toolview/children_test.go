package toolview_test

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/view"
)

func TestChildrenConflictingIndices(t *testing.T) {
	const list = `[{"kind":"list","each":"details.jobs","row":{"open":{"subsession":{"ref":".ref","index":".slot"}}}}]`
	r := toolview.New(compile(t, "example", `{"driver":["pi"],"tool":"audit","subsession":{"rpc":"audit.transcript"},
		"card":{"blocks":`+list+`},"detail":`+list+`}`))
	for _, conflict := range []string{`{"slot":3,"ref":{"id":"b"}}`, `{"slot":3}`, `{"slot":3,"ref":{"id":"a","incomplete":true}}`} {
		details := []byte(`{"jobs":[{"slot":3,"ref":{"id":"a"}},` + conflict + `,{"slot":4,"ref":{"id":"c"}}]}`)
		_, ch := r.Children("pi", "audit", details)
		if len(ch) != 1 || ch[0].Index != 4 || string(ch[0].Ref) != `{"id":"c"}` {
			t.Errorf("conflict %s: %+v", conflict, ch)
		}
		for _, lazy := range []bool{false, true} {
			d := r.Display("pi", view.Item{ToolName: "audit", Details: details, ToolSummary: lazy})
			if d == nil || len(d.Blocks) != 1 || !lazy && len(d.Detail) != 1 {
				t.Fatalf("lost rows: %+v", d)
			}
			for _, b := range append(d.Blocks, d.Detail...) {
				if len(b.Rows) != 3 || b.Rows[0].Open != nil || b.Rows[1].Open != nil || b.Rows[2].Open == nil || b.Rows[2].Open.Task != 4 {
					t.Fatalf("conflicting action: %+v", b.Rows)
				}
			}
		}
	}
}
