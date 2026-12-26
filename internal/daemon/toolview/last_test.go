package toolview_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/view"
)

func TestToolViewLastMatch(t *testing.T) {
	t.Parallel()
	r := toolview.New(compile(t, "tools", `{"driver":["pi"],"tool":"inspect","card":{"badge":"B",
    "title":{"last":"details.activities","where":{"path":".type","eq":"tool"},"select":".label","format":"preview","tone":"accent"},
    "blocks":[{"kind":"line","spans":{"last":"arguments.tags","select":".","bold":true}},
      {"kind":"list","each":"details.rows","row":{"spans":{"last":".acts","select":".n"}}}]}}`))
	cases := map[string]string{
		// A non-tool tail item is skipped; only the last tool item is selected.
		`[{"type":"tool","label":"old"},{"type":"tool","label":"new\nmore"},{"type":"text","label":"tail"}]`: "new…",
		// The last match lacks the field: no output and no fallback to earlier items.
		`[{"type":"tool","label":"old"},{"type":"tool"},{"type":"text","label":"tail"}]`: "",
	}
	for _, raw := range []string{`[{"type":"text","label":"tail"}]`, `[]`, `{"type":"tool","label":"x"}`} {
		cases[raw] = ""
	}
	for raw, want := range cases {
		item := view.Item{ToolName: "inspect", Details: json.RawMessage(`{"activities":` + raw + `}`)}
		d := r.Display("pi", item)
		if d == nil {
			t.Fatalf("%s: nil display", raw)
		}
		got := ""
		if len(d.Title) == 1 {
			got = d.Title[0].Text
			if d.Title[0].Tone != "accent" {
				t.Fatalf("%s: style %+v", raw, d.Title)
			}
		}
		if len(d.Title) > 1 || got != want {
			t.Fatalf("%s: title %+v, want %q", raw, d.Title, want)
		}
	}
	item := view.Item{ToolName: "inspect", Arguments: json.RawMessage(`{"tags":["a",7]}`),
		Details: json.RawMessage(`{"rows":[{"acts":[{"n":"r1"},{"n":"r2"}]},{"acts":[]}]}`)}
	d := r.Display("pi", item)
	if d == nil || len(d.Blocks) != 2 || d.Blocks[0].Spans[0].Text != "7" || !d.Blocks[0].Spans[0].Bold {
		t.Fatalf("scalar select %+v", d)
	}
	if rows := d.Blocks[1].Rows; len(rows) != 2 || rows[0].Spans[0].Text != "r2" || len(rows[1].Spans) != 0 {
		t.Fatalf("relative last %+v", rows)
	}
}

func TestToolViewLastBudget(t *testing.T) {
	t.Parallel()
	// Each row rescans the whole root list without a match; the work budget must stop it.
	r := toolview.New(compile(t, "tools", `{"driver":["pi"],"tool":"inspect","card":{"blocks":[{"kind":"list","each":"details.items",
    "row":{"spans":{"last":"details.items","where":{"path":".id","exists":true},"select":".id"}}}]}}`))
	item := view.Item{ToolName: "inspect", Details: json.RawMessage(`{"items":[{}` + strings.Repeat(",{ }", 4999) + `]}`)}
	if r.Display("pi", item) != nil {
		t.Fatal("repeated last scans exceeded work budget")
	}
	// A single reverse scan stops at the first match from the end.
	r = toolview.New(compile(t, "tools", `{"driver":["pi"],"tool":"inspect","card":{"blocks":[{"kind":"list","each":"details.items",
    "row":{"spans":{"last":"details.items","select":"."}}}]}}`))
	item.Details = json.RawMessage(`{"items":[1` + strings.Repeat(",2", 4999) + `]}`)
	if d := r.Display("pi", item); d == nil || len(d.Blocks[0].Rows) != 64 || d.Blocks[0].Rows[0].Spans[0].Text != "2" {
		t.Fatalf("bounded last %+v", d)
	}
}

func TestToolViewLastInvalid(t *testing.T) {
	t.Parallel()
	for i, title := range []string{
		`{"last":"details.a"}`, `{"last":"details.a","select":"details.b"}`, `{"last":"details.a","select":"arguments.b"}`,
		`{"last":"details.a","select":""}`, `{"last":"details.a","select":7}`, `{"last":"details.a","select":"..x"}`,
		`{"last":".a","select":".b"}`, `{"last":"details.a","select":".b","format":"script"}`,
		`{"last":"details.a","select":".b","where":"x"}`, `{"last":"details.a","select":".b","where":{"path":".x","gt":1}}`,
		`{"last":"details.a","select":".b","default":"x"}`, `{"last":"details.a","select":".b","map":{"x":"y"}}`,
		`{"last":"details.a","select":".b","tone":"red"}`, `{"last":"details.a","path":"details.b","select":".b"}`,
	} {
		raw := `{"driver":["pi"],"tool":"inspect","card":{"title":` + title + `}}`
		if tpl, err := toolview.Compile("tools", []byte(raw)); err == nil || tpl != nil {
			t.Errorf("case %d accepted: %s", i, title)
		}
	}
}
