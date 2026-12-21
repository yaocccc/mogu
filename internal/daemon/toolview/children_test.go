package toolview_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/view"
)

const auditView = `{"driver":["pi"],"tool":"audit","each":"details.jobs","index":".slot","ref":".ref","rpc":"audit.transcript","header":[{"kind":"line","spans":"Job"}],
	"collapseTools":true,"messages":{
		"user":{"source":"json_line","when":{"path":".request","exists":true},
			"blocks":[{"kind":"heading","text":{"path":".request"}}]},
		"assistant":{"source":"json","when":{"path":".ok","eq":true},
			"blocks":[{"kind":"code","value":{"path":".files","format":"lines"}}]}}}`

func TestSubsessionLayouts(t *testing.T) {
	for _, collapse := range []bool{false, true} {
		raw := auditView
		if !collapse {
			raw = strings.Replace(raw, `"collapseTools":true,`, "", 1)
		}
		r := toolview.New(compile(t, "cards", auditCard), transcript(t, "reports", raw))
		item := view.Item{ID: "i", ToolName: "audit", Details: []byte(`{"jobs":[{"slot":0,"ref":` + descriptor + `},{"slot":1,"ref":` + descriptor + `}]}`)}
		d := r.Display("pi", item)
		if d == nil || len(d.Blocks[0].Rows) != 2 {
			t.Fatal("missing rows")
		}
		for _, row := range d.Blocks[0].Rows {
			_, o := inspect(t, r, "pi", item, row.Action)
			wire, _ := json.Marshal(o)
			if o == nil || o.CollapseTools != collapse || strings.Contains(string(wire), `"collapseTools"`) != collapse {
				t.Fatalf("open %s", wire)
			}
		}
	}
}

func TestSubsessionHeaderBudget(t *testing.T) {
	raw := strings.Replace(auditView, `"Job"`, `{"path":".note"}`, 1)
	r := toolview.New(compile(t, "cards", auditCard), transcript(t, "reports", raw))
	big := strings.Repeat("<", 12<<10)
	item := view.Item{ID: "i", ToolName: "audit", Details: []byte(`{"jobs":[{"slot":0,"ref":` + descriptor + `,"note":"` + big + `"},{"slot":1,"ref":` + descriptor + `,"note":"ok"},{"slot":2,"ref":` + descriptor + `}]}`)}
	d := r.Display("pi", item)
	if d == nil || len(d.Blocks[0].Rows) != 3 {
		t.Fatal("lost task index on header overflow")
	}
	for i, want := range []string{big[:8192] + "…", "ok", ""} {
		_, o := inspect(t, r, "pi", item, d.Blocks[0].Rows[i].Action)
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
	r := toolview.New(transcript(t, "reports", auditView))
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
		got := r.ProjectMessages("pi", "audit", src, 8<<20)
		if len(got) != 1 || !reflect.DeepEqual(got[0], item) {
			t.Errorf("case %d: expected original item", i)
		}
	}
}

func TestSubsessionInvalidLayouts(t *testing.T) {
	for _, bad := range [][2]string{
		{`"collapseTools":true`, `"collapseTools":1`},
		{`"collapseTools":true`, `"intro":[{"kind":"list","each":".xs","row":{"open":{"subsession":{"ref":".id"}}}}]`},
		{`"audit.transcript"`, `"unsafe.delete"`}, {`"audit.transcript"`, `"undotted"`}, {`"pi"`, `"codex"`}, {`"index":".slot",`, ""},
		{`"spans":"Job"`, `"spans":"Job","collapsed":true`},
		{`"user"`, `"tool"`},
		{`"json_line"`, `"substring"`},
		{`"when":{"path":".ok","eq":true},`, ""},
		{`".ok"`, `"details.ok"`},
		{`".files"`, `"arguments.files"`},
		{`"kind":"heading","text":{"path":".request"}`, `"kind":"list","each":".xs","row":{"open":{"subsession":{"ref":".id"}}}`},
	} {
		raw := strings.Replace(auditView, bad[0], bad[1], 1)
		if _, err := toolview.CompileTranscript("reports", []byte(raw)); err == nil {
			t.Errorf("accepted %s -> %s", bad[0], bad[1])
		}
	}
	// Both trees fit separately, but their combined size exceeds 256.
	spans := "[" + strings.Repeat(`"x",`, 199) + `"x"]`
	raw := strings.Replace(auditView, `"Job"`, spans, 1)
	raw = strings.Replace(raw, `{"path":".request"}`, spans, 1)
	transcript(t, "reports", raw)
	for _, key := range []string{`"spans":[`, `"text":[`} {
		if _, err := toolview.CompileTranscript("reports", []byte(strings.Replace(raw, key, key+strings.Repeat(`"x",`, 56), 1))); err == nil {
			t.Errorf("accepted oversized tree at %s", key)
		}
	}
}

func TestChildrenConflictingIndices(t *testing.T) {
	r := toolview.New(compile(t, "cards", auditCard), transcript(t, "example", auditRecord))
	for _, conflict := range []string{`{"slot":3,"ref":{"id":"a"}}`, `{"slot":3,"ref":{"id":"b"}}`, `{"slot":3}`, `{"slot":3,"ref":{"id":"a","incomplete":true}}`} {
		details := []byte(`{"jobs":[{"slot":3,"ref":{"id":"a"}},` + conflict + `,{"slot":4,"ref":{"id":"c"}},{"ref":{"id":"d"}},{"slot":-1}]}`)
		_, ch := r.Children("pi", "audit", details)
		if len(ch) != 1 || ch[0].Index != 4 || string(ch[0].Ref) != `{"id":"c"}` {
			t.Errorf("conflict %s: %+v", conflict, ch)
		}
		for _, lazy := range []bool{false, true} {
			d := r.Display("pi", view.Item{ID: "i", ToolName: "audit", Details: details, ToolSummary: lazy})
			rows := d.Blocks[0].Rows
			if len(rows) != 3 || rows[0].Action != nil || rows[1].Action != nil || rows[2].Action == nil || rows[2].Key != "4" || len(d.Detail) != 0 {
				t.Fatalf("conflicting action: %+v", rows)
			}
		}
	}
}

func TestTranscriptMessageBudget(t *testing.T) {
	r := toolview.New(transcript(t, "reports", auditView))
	src := []view.Item{{Role: "user", Text: "preface\n" + `{"request":"read"}`}, {Role: "assistant", Text: `{"ok":true,"files":["a","b"]}`}}
	if !reflect.DeepEqual(r.ProjectMessages("codex", "audit", src, 8<<20), src) {
		t.Fatal("used a different driver's transcript declaration")
	}
	got := r.ProjectMessages("pi", "audit", src, 8<<20)
	if got[0].Display.Detail[0].Spans[0].Text != "read" || got[1].Display.Detail[0].Text != "• a\n• b" || src[0].Display != nil {
		t.Fatal("message projection")
	}
	raw, _ := json.Marshal(got[1].Display)
	budget := len(raw) + len(`,"display":`)
	got = r.ProjectMessages("pi", "audit", src, budget)
	if got[0].Display != nil || got[1].Display == nil || !reflect.DeepEqual(r.ProjectMessages("pi", "audit", src, budget-1), src) {
		t.Fatal("newest first budget")
	}
}
