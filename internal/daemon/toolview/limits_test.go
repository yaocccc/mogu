package toolview_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/view"
)

const simple = `{"driver":["pi"],"tool":"inspect","card":{"title":"Title"}}`

func TestToolViewInvalidDeclarations(t *testing.T) {
	fields := []string{
		`"card":{"bad":1}`, `"card":{"title":"bad\u001b[31m"}`, `"expanded":1,"card":{"title":"ok"}`,
		`"genericDetail":1,"card":{"title":"ok"}`, `"genericDetail":"true","card":{"title":"ok"}`,
		`"genericDetail":null,"card":{"title":"ok"}`, `"card":{"title":"ok","genericDetail":true}`,
		`"card":{"title":{"path":"text"}}`, `"card":{"title":{"path":"details..x"}}`,
		`"card":{"title":{"path":"arguments.a.b.c.d.e.f.g.h"}}`, `"card":{"title":{"path":".outside"}}`,
		`"card":{"title":{"path":"details.id","format":"script"}}`, `"card":{"title":{"text":"x","tone":"red"}}`,
		`"card":{"badge":{"path":"details.x","map":{"done":{"text":"✓","italic":1}}}}`,
		`"card":{"title":{"first":["fallback",{"bad":1}]}}`, `"card":{"title":{"count":"details.items","where":{"path":".x","gt":0}}}`,
		`"card":{"title":"Title"},"when":{"path":"details.x","eq":1,"ne":0}`, `"card":{"title":"Title"},"when":{"all":[]}`,
		`"card":{"blocks":[{"kind":"output","path":"text"}]}`, `"card":{"blocks":[{"kind":"output","max_lines":0}]}`,
		`"card":{"blocks":[{"kind":"list","each":"details.a","row":{"spans":"x"},"max_rows":65}]}`,
		`"card":{"blocks":[{"kind":"list","each":"details.a","row":{"blocks":[{"kind":"list","each":".a","row":{"blocks":[{"kind":"list","each":".a","row":{"spans":"x"}}]}}]}}]}`,
		`"card":{"blocks":[{"kind":"table"}]}`, `"card":{"blocks":[{"kind":"section","blocks":[]}]}`,
		`"card":{"blocks":[{"kind":"list","each":"details.a","row":{"open":{"subsession":{"ref":".ref"}}}}]}`,
		`"card":{"title":"x"},"subsession":{"rpc":"unsafe.delete"}`, `"card":{"title":"x"},"subsession":{"rpc":"undotted"}`,
		`"card":{"title":"x"},"subsession":{"rpc":"ok.transcript","intro":[{"kind":"list","each":".more","row":{"open":{"subsession":{"ref":".ref"}}}}]}`,
		`"card":{"title":"x"},"usage":{"each":"details.items","index":".index","final":{"usage":[".usage"]}}`,
		`"card":{"title":"x"},"usage":{"each":"details.items","index":".index","batch":[".batch"],"live":{"input":".i","output":".o","turns":".t"}}`,
		`"card":{"title":[` + strings.Repeat(`"x",`, 256) + `"x"]}`,
	}
	invalid := []string{"", `null`, simple + ` {}`, strings.Replace(simple, `"pi"`, `"pi","pi"`, 1), strings.Replace(simple, `"pi"`, `"other"`, 1), strings.Replace(simple, `"inspect"`, `"a.b"`, 1), strings.Replace(simple, `"tool":`, `"tool":"bad","tool":`, 1), strings.Repeat(" ", 65536) + simple}
	for _, f := range fields {
		invalid = append(invalid, `{"driver":["pi"],"tool":"inspect",`+f+`}`)
	}
	for i, raw := range invalid {
		if tpl, err := toolview.Compile("tools", []byte(raw)); err == nil || tpl != nil {
			t.Errorf("case %d accepted: %.120s", i, raw)
		}
	}
	if _, err := toolview.Compile("bad\x1b", []byte(simple)); err == nil {
		t.Fatal("unsafe plugin id accepted")
	}
}

func TestCodexMCPExactToolName(t *testing.T) {
	const tmpl = `{"driver":["codex"],"tool":"%s","card":{"title":"Match"}}`
	r := toolview.New(compile(t, "a", fmt.Sprintf(tmpl, "alpha/search")),
		compile(t, "b", fmt.Sprintf(tmpl, "beta/search")), compile(t, "plain", fmt.Sprintf(tmpl, "search")))
	for name, plugin := range map[string]string{"alpha/search": "a", "beta/search": "b", "search": "plain", "ns.search": "plain"} {
		if d := r.Display("codex", view.Item{ToolName: name}); d == nil || d.Plugin != plugin {
			t.Errorf("wrong %s: %+v", name, d)
		}
	}
	for _, name := range []string{"other/search", "ALPHA/search", "alpha/other.search", "ns.alpha/search", "alpha/search/sub"} {
		if r.Has("codex", name) {
			t.Errorf("inexact match: %s", name)
		}
	}
	for _, spec := range []string{fmt.Sprintf(tmpl, "/search"), fmt.Sprintf(tmpl, "alpha/"), fmt.Sprintf(tmpl, "a/b/c"),
		strings.Replace(simple, "inspect", "alpha/search", 1),
		strings.Replace(fmt.Sprintf(tmpl, "alpha/search"), `"codex"`, `"unknown"`, 1),
		strings.Replace(fmt.Sprintf(tmpl, "alpha/search"), `"codex"`, `"codex","pi"`, 1)} {
		if _, err := toolview.Compile("test", []byte(spec)); err == nil {
			t.Errorf("invalid qualified tool: %s", spec)
		}
	}
}

func TestToolViewRegistryAndFailure(t *testing.T) {
	item := view.Item{ToolName: "ns.sub.inspect", Role: "tool"}
	for _, r := range []*toolview.Registry{nil, {}, toolview.New(nil)} {
		if r.Has("pi", item.ToolName) || r.Display("pi", item) != nil {
			t.Fatal("empty registry")
		}
		if rpc, c := r.Children("pi", item.ToolName, nil); rpc != "" || c != nil {
			t.Fatal("empty children")
		}
		if l, f := r.Usage("pi", item.ToolName, "id", nil); l != nil || f != nil {
			t.Fatal("empty usage")
		}
	}
	a, z := compile(t, "a", simple), compile(t, "z", simple)
	for _, r := range []*toolview.Registry{toolview.New(a, z), toolview.New(z, a)} {
		if !r.Has("pi", item.ToolName) || r.Display("pi", item).Plugin != "a" || r.Has("codex", item.ToolName) || r.Has("pi", "inspect_more") || r.Has("pi", "Inspect") {
			t.Fatal("wrong winner or inexact match")
		}
	}
	r := toolview.New(a, compile(t, "tools", workerView), usage(t, "tools", workerUsage), transcript(t, "reports", workerTranscript))
	for _, raw := range []string{`{"x":`, `{} []`, `{"x":1,"x":2}`, strings.Repeat("[", 80) + strings.Repeat("]", 80), strings.Repeat(" ", 2<<20) + `{}`, `[0` + strings.Repeat(",0", 65536) + `]`} {
		item.Details = json.RawMessage(raw)
		if r.Display("pi", item) != nil {
			t.Errorf("invalid payload accepted: %.30s", raw)
		}
	}
	item.ToolName = "worker"
	item.Details = json.RawMessage(`{"kind":"other"}`)
	if d := r.Display("pi", item); d != nil {
		t.Fatal("condition did not gate display")
	}
	if rpc, ch := r.Children("pi", item.ToolName, item.Details); rpc != "" || len(ch) != 0 {
		t.Fatal("condition did not gate children")
	}
	if l, f := r.Usage("pi", item.ToolName, "call", item.Details); len(l)+len(f) != 0 {
		t.Fatal("condition did not gate usage")
	}
}

func TestToolViewSanitizeFormatAndClip(t *testing.T) {
	r := toolview.New(compile(t, "tools", `{"driver":["pi"],"tool":"inspect",
    "card":{"title":[{"path":"arguments.title"},{"path":"details.at","format":"time"},{"path":"details.duration","format":"duration"}],
    "blocks":[{"kind":"text","value":[{"text":"one\n","bold":true},{"path":"details.note"},"\nthree"],"max_lines":2},
      {"kind":"line","spans":{"path":"details.mark","strike":true}},{"kind":"code","value":"a\nb","max_lines":1},{"kind":"output","max_lines":1}]}}`))
	item := view.Item{ToolName: "inspect", Arguments: json.RawMessage(`{"title":"\u001b[2J测试\u001b[0m\u0000\u0080\u202e"}`), Details: json.RawMessage(`{"at":1000,"duration":1500,"note":"two\nextra","mark":"old"}`), Text: "\x1b]52;c;secret\aok\r\xff\n" + strings.Repeat("z", 100000)}
	d := r.Display("pi", item)
	if d == nil || d.Title[0].Text != "测试" || d.Title[1].Text != "1970-01-01T00:00:01Z" || d.Title[2].Text != "1.5s" {
		t.Fatalf("header %+v", d)
	}
	b := d.Blocks
	if len(b[0].Spans) != 2 || !b[0].Spans[0].Bold || b[0].Spans[1].Text != "two" || b[0].Omitted != 2 || !b[1].Spans[0].Strike || b[2].Text != "a" || b[2].Omitted != 1 || b[3].Omitted != 1 || b[3].Text != "ok�" || !utf8.ValidString(b[3].Text) {
		t.Fatalf("blocks %+v", b)
	}
}

func TestToolViewPreview(t *testing.T) {
	r := toolview.New(compile(t, "a", `{"driver":["pi"],"tool":"inspect","card":{"title":{"path":"details.s","format":"preview","default":"empty"}}}`))
	for raw, want := range map[string]string{
		`["preview","private"]`: "preview", `"first\nsecond"`: "first…",
		`"\u001b[31mred\u001b[0m"`: "red", `[]`: "empty", `[{}]`: "empty",
		`"` + strings.Repeat("界", 97) + `"`: strings.Repeat("界", 96) + "…",
	} {
		item := view.Item{ToolName: "inspect", Details: json.RawMessage(`{"s":` + raw + `}`)}
		if d := r.Display("pi", item); d == nil || len(d.Title) != 1 || d.Title[0].Text != want {
			t.Fatalf("preview %s: %+v, want %q", raw, d, want)
		}
	}
}

const reviewView = `{"driver":["pi"],"tool":"inspect","card":{"title":"Review","blocks":[
 {"kind":"button","key":"report","label":"Read","when":{"path":"details.hidden","ne":true},"on":{"click":{"view":"report","label":"Read review"}}}]},
 "views":{"report":{"title":"Report","blocks":[{"kind":"output"}]}}}`

func TestToolViewGenericDetail(t *testing.T) {
	r := toolview.New(compile(t, "review", reviewView))
	item := view.Item{ID: "parent", ToolName: "inspect", Text: "body"}
	for _, summary := range []bool{false, true} {
		item.ToolSummary = summary
		d := r.Display("pi", item)
		wire, _ := json.Marshal(d)
		if d == nil || !d.GenericDetail || d.Detail != nil || !strings.Contains(string(wire), `"genericDetail":true`) || strings.Contains(string(wire), "body") {
			t.Fatalf("unexpected card: %s", wire)
		}
		button := d.Blocks[0]
		if button.Kind != "button" || button.Key != "report" || button.Label != "Read" || button.Action.Label != "Read review" {
			t.Fatal(button)
		}
		blocks, o := inspect(t, r, "pi", item, button.Action)
		if blocks[0].Text != "body" || o != nil {
			t.Fatal("review view")
		}
		other := item
		other.Details = []byte(`{"hidden":true}`)
		if _, _, err := r.Named("pi", other, toolview.Scope{}, button.Action.ID); err != toolview.ErrTarget {
			t.Fatal("hidden button")
		}
	}
}

func TestToolViewGenericDetailCardBudget(t *testing.T) {
	// Uniform metadata can share one span. A differently styled hint must not.
	const raw = `{"driver":["pi"],"tool":"inspect",
		"card":{"blocks":[{"kind":"list","each":"details.items","row":{
			"meta":["a","b","c","d","e","f","g","h","i","j"],
			"hint":[{"text":"first activity","tone":"dim"},{"text":"second activity","tone":"dim","bold":true}]}}]}}`
	item := view.Item{ToolName: "inspect", Details: json.RawMessage(`{"items":[{}` + strings.Repeat(",{}", 39) + `]}`)}
	r := toolview.New(compile(t, "tools", raw))
	d := r.Display("pi", item)
	if d == nil || len(d.Blocks[0].Rows) != 40 {
		t.Fatal("lost rows")
	}
	for _, row := range d.Blocks[0].Rows {
		if len(row.Meta) != 1 || row.Meta[0].Text != "abcdefghij" || len(row.Hint) != 2 || row.Hint[0].Bold || !row.Hint[1].Bold {
			t.Fatalf("changed text or style: %+v", row)
		}
	}
	large := item
	large.Details = json.RawMessage(`{"items":[{}` + strings.Repeat(",{}", 63) + `]}`)
	if r.Display("pi", large) != nil {
		t.Fatal("card still over budget must fall back as a whole")
	}
}

func TestOversizedReportKeepsTaskIndex(t *testing.T) {
	raw := strings.Replace(auditRecord, `"rpc":`, `"intro":[{"kind":"text","value":{"path":".title"}}],"rpc":`, 1)
	r := toolview.New(compile(t, "tools", auditCard), transcript(t, "reader", raw))
	for _, report := range []string{strings.Repeat("x", 70<<10), strings.Repeat("<", 12<<10)} {
		item := view.Item{ID: "parent", ToolName: "audit", Details: []byte(`{"jobs":[{"slot":0,"title":"first","ref":` + descriptor + `,"report":"` + report + `"},{"slot":1,"title":"second","ref":` + descriptor + `,"report":"ok"}]}`)}
		d := r.Display("pi", item)
		_, children := r.Children("pi", item.ToolName, item.Details)
		if len(d.Blocks[0].Rows) != 2 || len(children) != 2 {
			t.Fatal("lost index")
		}
		for i, row := range d.Blocks[0].Rows {
			blocks, o := inspect(t, r, "pi", item, row.Action)
			body := fixtureText(blocks[0].Spans)
			if o == nil || o.Task != i || len(o.Intro) == 0 || row.Open != nil || children[i].Index != i || len(children[i].Ref) == 0 || i == 0 && !strings.HasSuffix(body, "…") || i == 1 && body != "ok" {
				t.Fatalf("lost recording %d: %+v", i, o)
			}
		}
	}
}

func TestToolViewBoundedWorkAndWireSize(t *testing.T) {
	item := view.Item{ToolName: "inspect", Text: strings.Repeat("<", 1500)}
	r := toolview.New(compile(t, "tools", `{"driver":["pi"],"tool":"inspect","card":{"blocks":[{"kind":"output"}]}}`))
	if r.Display("pi", item) != nil {
		t.Fatal("escaped card exceeds 8KiB")
	}
	r = toolview.New(compile(t, "tools", reviewView))
	item.ID = "parent"
	item.Text = strings.Repeat("x", 65536)
	d := r.Display("pi", item)
	blocks, _ := inspect(t, r, "pi", item, d.Blocks[0].Action)
	if d == nil || len(d.Title) == 0 || d.Detail != nil || len(blocks) != 1 || !strings.HasSuffix(blocks[0].Text, "…") {
		t.Fatal("oversize view removed card or exceeded budget")
	}
	item.ToolSummary = true
	if r.Display("pi", item) == nil {
		t.Fatal("view evaluated for summary")
	}
	item.ToolSummary = false
	list := `{"driver":["pi"],"tool":"inspect","card":{"blocks":[{"kind":"list","each":"details.items","row":{"spans":%s}}]}}`
	items := make([]int, 5000)
	for i := range items {
		items[i] = i
	}
	item.Details, _ = json.Marshal(map[string]any{"items": items})
	r = toolview.New(compile(t, "tools", fmt.Sprintf(list, `"x"`)), transcript(t, "reports", `{"driver":["pi"],"tool":"inspect","each":"details.items","index":".","ref":".ref","rpc":"demo.transcript"}`))
	if d := r.Display("pi", item); d == nil || len(d.Blocks[0].Rows) != 64 || d.Blocks[0].Omitted != 4936 {
		t.Fatalf("row cap %+v", d)
	}
	if _, children := r.Children("pi", item.ToolName, item.Details); len(children) != 64 || children[63].Index != 63 {
		t.Fatal("undeclared child or incorrect index")
	}
	r = toolview.New(compile(t, "tools", fmt.Sprintf(list, `{"count":"details.items","where":{"path":".id","exists":false}}`)))
	if d := r.Display("pi", item); d != nil {
		t.Fatal("repeated counts exceeded work budget")
	}
}
