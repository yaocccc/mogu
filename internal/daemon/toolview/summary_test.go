package toolview_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/view"
)

func summarySource(t *testing.T, raw string) *toolview.Template {
	t.Helper()
	s, err := toolview.CompileSummary("plan", []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSummarySourceValidation(t *testing.T) {
	for _, fields := range []string{
		`"card":{}`, `"card":{"blocks":[]}`, `"card":{"blocks":[{"kind":"output"}],"title":"Plan"}`,
		`"card":{"blocks":[{"kind":"output"}],"badge":"ok"}`, `"expanded":true,"card":{"blocks":[{"kind":"output"}]}`,
		`"views":{"v":{"title":"v","blocks":[{"kind":"output"}]}},"card":{"blocks":[{"kind":"output"}]}`,
		`"card":{"blocks":[{"kind":"button","key":"k","label":"Go","on":{"click":{"view":"v"}}}]}`,
		`"card":{"blocks":[{"kind":"list","each":"details.rows","row":{"key":".id","on":{"click":{"view":"v","label":"Go"}}}}]}`,
		`"card":{"blocks":[{"kind":"list","each":"details.rows","row":{"spans":"x","collapsed":true}}]}`,
		`"card":{"blocks":[{"kind":"text","value":{"path":"session.secret"}}]}`,
		`"card":{"blocks":[{"kind":"line","spans":{"elapsed":{"from":"details.start"}}}]}`,
		`"card":{"blocks":[{"kind":"line","spans":{"countBy":"details.rows","key":".id","when":{"path":"private.data","exists":true}}}]}`,
	} {
		if s, err := toolview.CompileSummary("p", []byte(`{"driver":["pi"],"tool":"inspect",`+fields+`}`)); err == nil || s != nil {
			t.Errorf("accepted %s", fields)
		}
	}
}

func TestSummarySourceLatestOnly(t *testing.T) {
	s := summarySource(t, `{"driver":["pi"],"tool":"inspect","when":{"path":"details.skip","ne":true},"card":{"blocks":[{"kind":"text","value":{"path":"arguments.name"}}]}}`)
	var r *toolview.Registry
	old := view.Item{Role: "tool", ToolName: "inspect", Arguments: json.RawMessage(`{"name":"old"}`)}
	latest := view.Item{Role: "tool", ToolName: "ns.inspect", Running: true, Arguments: json.RawMessage(`{"name":"new"}`)}
	items := []view.Item{old, latest, {Role: "assistant", ToolName: "inspect", Arguments: old.Arguments}, {Role: "tool", ToolName: "other", Arguments: old.Arguments}}
	if got := r.Summary(s, "pi", items); len(got) != 1 || len(got[0].Spans) != 1 || got[0].Spans[0].Text != "new" {
		t.Fatalf("running match: %+v", got)
	}
	if r.Summary(s, "codex", items) != nil || r.Summary(nil, "pi", items) != nil || r.Summary(s, "pi", items[2:]) != nil {
		t.Fatal("unmatched source rendered")
	}
	for name, mutate := range map[string]func(*view.Item){
		"missing":  func(i *view.Item) { i.Arguments = nil },
		"empty":    func(i *view.Item) { i.Arguments = json.RawMessage(`{}`) },
		"when":     func(i *view.Item) { i.Details = json.RawMessage(`{"skip":true}`) },
		"deferred": func(i *view.Item) { i.DeferredBytes = 42 },
		"preview":  func(i *view.Item) { i.ToolSummary = true },
		"invalid":  func(i *view.Item) { i.Details = json.RawMessage(`{`) },
		"input":    func(i *view.Item) { i.Details = json.RawMessage(strings.Repeat(" ", 2<<20) + `{}`) },
		"wire":     func(i *view.Item) { i.Arguments = json.RawMessage(`{"name":"` + strings.Repeat("<", 2000) + `"}`) },
	} {
		item := latest
		mutate(&item)
		if got := r.Summary(s, "pi", []view.Item{old, item}); got != nil {
			t.Errorf("%s: expected no fallback, got %.60v", name, got)
		}
	}
	window := make([]view.Item, 8193)
	window[0] = old
	if r.Summary(s, "pi", window) != nil || len(r.Summary(s, "pi", window[:8192])) != 1 {
		t.Fatal("wrong scan window")
	}
}

func TestSummarySourceIndependent(t *testing.T) {
	s := summarySource(t, `{"driver":["codex"],"tool":"alpha/search","card":{"blocks":[{"kind":"text","value":"summary"}]}}`)
	r := toolview.New(s, compile(t, "inline", simple))
	item := view.Item{Role: "toolResult", ToolName: "alpha/search", Details: json.RawMessage(`{"ok":true}`)}
	if s.Kind() != "summary" || r.Has("codex", item.ToolName) || !r.Has("pi", "inspect") || len(r.Summary(s, "codex", []view.Item{item})) != 1 {
		t.Fatal("summary registered as a card or failed to match")
	}
	for _, raw := range []json.RawMessage{nil, json.RawMessage("null")} {
		item.Details = raw
		if r.Summary(s, "codex", []view.Item{item}) != nil {
			t.Errorf("literal rendered without tool data: %s", raw)
		}
	}
	item.Details = json.RawMessage(`{}`)
	item.ToolName = "ns.alpha/search"
	if r.Summary(s, "codex", []view.Item{item}) != nil {
		t.Fatal("inexact MCP address matched")
	}
}

func TestSummarySourceHidesRefs(t *testing.T) {
	r := toolview.New(transcript(t, "reader", `{"driver":["pi"],"tool":"inspect","each":"details.rows","index":".id","ref":".child.ref","rpc":"reader.transcript"}`))
	s := summarySource(t, `{"driver":["pi"],"tool":"inspect","card":{"blocks":[
		{"kind":"text","value":{"path":"details","format":"json"}},
		{"kind":"list","each":"details.rows","row":{"spans":[{"path":".name"},{"path":".child.ref.secret"},{"path":".child","format":"json"}]}}
	]}}`)
	item := view.Item{Role: "tool", ToolName: "inspect", Details: json.RawMessage(`{"rows":[{"id":1,"name":"public","child":{"ref":{"secret":"PRIVATE"}}}]}`)}
	got, err := json.Marshal(r.Summary(s, "pi", []view.Item{item}))
	if err != nil || !strings.Contains(string(got), "public") || strings.Contains(string(got), "PRIVATE") {
		t.Fatalf("redaction: %s (%v)", got, err)
	}
}
