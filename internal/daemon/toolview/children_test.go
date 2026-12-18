package toolview_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/view"
)

const auditView = `{"driver":["pi"],"tool":"audit","subsession":{"rpc":"audit.transcript",
	"collapseTools":true,"messages":{
		"user":{"source":"json_line","when":{"path":".request","exists":true},
			"blocks":[{"kind":"heading","text":{"path":".request"}}]},
		"assistant":{"source":"json","when":{"path":".ok","eq":true},
			"blocks":[{"kind":"code","value":{"path":".files","format":"lines"}}]}}},
	"detail":[{"kind":"list","each":"details.jobs","row":{"spans":"Job","open":{"subsession":{"ref":".ref"}}}}]}`

func TestSubsessionLayouts(t *testing.T) {
	for _, collapse := range []bool{false, true} {
		raw := auditView
		if !collapse {
			raw = strings.Replace(raw, `"collapseTools":true,`, "", 1)
		}
		r := toolview.New(compile(t, "reports", raw))
		d := r.Display("pi", view.Item{ToolName: "audit", Details: []byte(`{"jobs":[{"ref":1},{"ref":2}]}`)})
		if d == nil || len(d.Detail) != 1 || len(d.Detail[0].Rows) != 2 {
			t.Fatalf("missing opens: %+v", d)
		}
		for _, row := range d.Detail[0].Rows {
			wire, _ := json.Marshal(row.Open)
			if row.Open == nil || row.Open.CollapseTools != collapse || strings.Contains(string(wire), `"collapseTools"`) != collapse {
				t.Fatalf("open %s", wire)
			}
		}
	}
}

func TestSubsessionHeaderBudget(t *testing.T) {
	raw := strings.Replace(auditView, `"collapseTools"`, `"header":[{"kind":"text","value":{"path":".note"}}],"collapseTools"`, 1)
	r := toolview.New(compile(t, "reports", raw))
	details := []byte(`{"jobs":[{"ref":1,"note":"` + strings.Repeat("<", 12<<10) + `"},{"ref":2,"note":"ok"},{"ref":3}]}`)
	d := r.Display("pi", view.Item{ToolName: "audit", Details: details})
	if d == nil || len(d.Detail) != 1 || len(d.Detail[0].Rows) != 3 {
		t.Fatal("lost task index on header overflow")
	}
	for i, want := range []string{"…", "ok", ""} {
		o := d.Detail[0].Rows[i].Open
		if o == nil || o.Task != i {
			t.Fatalf("lost action %d", i)
		}
		wire, _ := json.Marshal(o)
		if want == "" {
			if strings.Contains(string(wire), `"header"`) {
				t.Errorf("unexpected header: %s", wire)
			}
		} else if len(o.Header) != 1 || len(o.Header[0].Spans) != 1 || o.Header[0].Spans[0].Text != want {
			t.Errorf("wrong header for task %d", i)
		}
	}
}

func TestSubsessionMessageFallback(t *testing.T) {
	r := toolview.New(compile(t, "reports", auditView))
	const answer = `{"ok":true,"files":["a"]}`
	largeLine := `{"example":[` + strings.Repeat("0,", 33000) + "0]}\n"
	for i, item := range []view.Item{
		{Role: "user", Text: `{"request":"embedded"} trailing`},
		{Role: "assistant", Text: "preface\n" + answer},
		{Role: "assistant", Text: `{"ok":false,"files":[1]}`},
		{Role: "assistant", Text: `{"ok":true,"files":[]}`},
		{Role: "assistant", Text: `{"ok":true,"files":`},
		{Role: "assistant", Text: answer + strings.Repeat(" ", 2<<20)},
		{Role: "assistant", Text: `{"ok":true,"files":"` + strings.Repeat("<", 12000) + `"}`},
		{Role: "user", Text: strings.Repeat(largeLine, 2) + `{"request":"over node budget"}`},
		{Role: "tool", Text: answer},
	} {
		src := []view.Item{item}
		got := r.ProjectMessages("audit", src, 8<<20)
		if len(got) != 1 || !reflect.DeepEqual(got[0], item) {
			t.Errorf("case %d: expected original item", i)
		}
	}
}

func TestSubsessionInvalidLayouts(t *testing.T) {
	for _, bad := range [][2]string{
		{`"collapseTools":true`, `"collapseTools":1`},
		{`"collapseTools":true`, `"header":[{"kind":"list","each":".xs","row":{"open":{"subsession":{"ref":".id"}}}}]`},
		{`"spans":"Job"`, `"spans":"Job","collapsed":true`},
		{`"user"`, `"tool"`},
		{`"json_line"`, `"substring"`},
		{`"when":{"path":".ok","eq":true},`, ""},
		{`".ok"`, `"details.ok"`},
		{`".files"`, `"arguments.files"`},
		{`"kind":"heading","text":{"path":".request"}`, `"kind":"list","each":".xs","row":{"open":{"subsession":{"ref":".id"}}}`},
	} {
		raw := strings.Replace(auditView, bad[0], bad[1], 1)
		if _, err := toolview.Compile("reports", []byte(raw)); err == nil {
			t.Errorf("accepted %s -> %s", bad[0], bad[1])
		}
	}
	// Both trees fit separately, but their combined size exceeds 256.
	spans := "[" + strings.Repeat(`"x",`, 199) + `"x"]`
	raw := strings.Replace(auditView, `"Job"`, spans, 1)
	raw = strings.Replace(raw, `{"path":".request"}`, spans, 1)
	compile(t, "reports", raw)
	for _, key := range []string{`"spans":[`, `"text":[`} {
		if _, err := toolview.Compile("reports", []byte(strings.Replace(raw, key, key+strings.Repeat(`"x",`, 56), 1))); err == nil {
			t.Errorf("accepted oversized tree at %s", key)
		}
	}
}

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
