package toolview_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/view"
)

func countByTitle(t *testing.T, title, tasks string) []view.PluginSpan {
	t.Helper()
	r := toolview.New(compile(t, "tools", `{"driver":["pi"],"tool":"inspect","card":{"badge":"B","title":`+title+`}}`))
	d := r.Display("pi", view.Item{ToolName: "inspect", Details: json.RawMessage(`{"tasks":` + tasks + `}`)})
	if d == nil {
		t.Fatalf("%s: nil display", tasks)
	}
	return d.Title
}

func TestToolViewCountBy(t *testing.T) {
	t.Parallel()
	withMissing := `{"countBy":"details.tasks","key":".mode","missing":"task","tone":"muted","bold":true}`
	plain := `{"countBy":"details.tasks","key":".mode"}`
	cases := []struct{ title, tasks, want string }{
		// First-seen order, no pluralization, trimmed keys, nulls skipped.
		{withMissing, `[{"mode":"executor"},null,{"mode":"review"},{"mode":" executor "},{"mode":"executor"}]`, "3 executor 1 review"},
		// Empty, non-string, multi-line or overlong keys use the missing literal.
		{withMissing, `[{"mode":""},{"mode":7},{},{"mode":"a b"},{"mode":"x\ny"},{"mode":"` + strings.Repeat("k", 129) + `"},"s",{"mode":"review"}]`, "7 task 1 review"},
		// Without missing such items are skipped.
		{plain, `[{"mode":" "},{"mode":null},{"mode":"review"}]`, "1 review"},
		{plain, `[{"mode":" "}]`, ""},
		{withMissing, `[]`, ""},
		{withMissing, `[null]`, ""},
		{withMissing, `{"mode":"x"}`, ""},
		{`{"countBy":"details.tasks","key":"."}`, `["a","b","a"]`, "2 a 1 b"},
	}
	for _, c := range cases {
		got := countByTitle(t, c.title, c.tasks)
		if c.want == "" {
			if got != nil {
				t.Errorf("%s: got %+v, want none", c.tasks, got)
			}
			continue
		}
		if len(got) != 1 || got[0].Text != c.want {
			t.Errorf("%s: got %+v, want %q", c.tasks, got, c.want)
			continue
		}
		if c.title == withMissing && (got[0].Tone != "muted" || !got[0].Bold) {
			t.Errorf("%s: style %+v", c.tasks, got[0])
		}
	}
}

func TestToolViewCountByGroupLimit(t *testing.T) {
	t.Parallel()
	items := func(n int) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = fmt.Sprintf(`{"mode":"m%d"}`, i)
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	title := `{"countBy":"details.tasks","key":".mode"}`
	if got := countByTitle(t, title, items(64)); len(got) != 1 || !strings.HasSuffix(got[0].Text, "1 m63") {
		t.Fatalf("64 groups: %+v", got)
	}
	// One group too many yields nothing rather than a partial count.
	if got := countByTitle(t, title, items(65)); got != nil {
		t.Fatalf("65 groups rendered %+v", got)
	}
	// Repeated grouping over a large list stays within the work budget.
	many := `{"items":[{}` + strings.Repeat(",{ }", 4999) + `]}`
	if rowDisplay(t, `"spans":"r","hint":{"countBy":"details.items","key":".mode","missing":"task"}`, many) != nil {
		t.Fatal("repeated countBy exceeded work budget")
	}
}

func TestToolViewCountByRejected(t *testing.T) {
	t.Parallel()
	for i, title := range []string{
		`{"countBy":"details.tasks"}`, `{"countBy":"details.tasks","key":"details.mode"}`,
		`{"countBy":"details.tasks","key":".mode","missing":""}`, `{"countBy":"details.tasks","key":".mode","missing":"a b"}`,
		`{"countBy":"details.tasks","key":".mode","missing":7}`, `{"countBy":"details.tasks","key":".mode","where":{"path":".a","exists":true}}`,
		`{"countBy":".tasks","key":".mode"}`, `{"countBy":"details.tasks","key":""}`,
	} {
		raw := `{"driver":["pi"],"tool":"inspect","card":{"title":` + title + `}}`
		if tpl, err := toolview.Compile("tools", []byte(raw)); err == nil || tpl != nil {
			t.Errorf("case %d accepted: %s", i, title)
		}
	}
}
