package toolview_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/view"
)

func usage(t *testing.T, plugin, raw string) *toolview.Template {
	t.Helper()
	tpl, err := toolview.CompileUsage(plugin, []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return tpl
}

const auditCard = `{"driver":["pi"],"tool":"audit","card":{"title":"Audit","blocks":[
 {"kind":"list","each":"details.jobs","max_rows":3,"row":{"key":".slot","spans":{"path":".title"},"when":{"path":".hide","ne":true},"on":{"click":{"view":"job","label":"Inspect"}}}}]},
 "views":{"job":{"each":"details.jobs","key":".slot","title":{"path":".title"},"blocks":[
 {"kind":"text","value":{"path":".report"}},
 {"kind":"list","each":".activity","tail":5,"row":{"key":".id","spans":{"path":".text"},"collapsed":true}}
 ]}}}`

func inspect(t *testing.T, r *toolview.Registry, driver string, item view.Item, action *view.DisplayAction) []view.DisplayBlock {
	t.Helper()
	if action == nil {
		t.Fatal("no action")
	}
	v, err := r.Named(driver, item, toolview.Scope{}, action.ID)
	if err != nil || v == nil || v.Container != "inspector" || v.Title == "" {
		t.Fatalf("inspector: %+v %v", v, err)
	}
	wire, err := json.Marshal(map[string]any{"open": v})
	if err != nil || len(wire) > 64<<10 {
		t.Fatalf("unsafe wire: %d %v", len(wire), err)
	}
	return v.Blocks
}

func TestNamedIdentity(t *testing.T) {
	t.Parallel()
	tpl := compile(t, "card", auditCard)
	r := toolview.New(tpl)
	s := toolview.Scope{Session: "s"}
	const a = `{"slot":7,"title":"one","report":"first"}`
	const b = `{"slot":0,"title":"two","report":"second"}`
	item := view.Item{ID: "parent", ToolName: "audit", Details: []byte(`{"jobs":[` + a + "," + b + `]}`)}
	d := r.DisplayFor("pi", item, s)
	row := d.Blocks[0].Rows[0]
	if row.Action == nil || row.Key != "7" || row.Action.Label != "Inspect" || len(d.Detail) != 0 || !d.GenericDetail {
		t.Fatalf("card: %+v", row)
	}
	target := row.Action.ID
	item.Details = []byte(`{"jobs":[` + b + "," + strings.Replace(a, "first", "updated", 1) + `]}`)
	if r.DisplayFor("pi", item, s).Blocks[0].Rows[1].Action.ID != target {
		t.Fatal("unstable target")
	}
	v, err := r.Named("pi", item, s, target)
	if err != nil || v.Title != "one" || v.Blocks[0].Spans[0].Text != "updated" {
		t.Fatalf("wrong row: %+v %v", v, err)
	}
	deny := func(r *toolview.Registry, item view.Item, s toolview.Scope, id string) {
		t.Helper()
		if v, err := r.Named("pi", item, s, id); err != toolview.ErrTarget || v != nil {
			t.Fatalf("accepted stale or forged target: %v", err)
		}
	}
	deny(toolview.New(tpl), item, s, target)
	deny(r, item, s, "")
	deny(r, item, s, "!"+target[1:])
	deny(r, item, toolview.Scope{Session: "other"}, target)
	other := item
	other.ID = "other"
	deny(r, other, s, target)
	other.ID = ""
	if r.DisplayFor("pi", other, s).Blocks[0].Rows[0].Action != nil {
		t.Fatal("target without parent")
	}
	for _, jobs := range []string{b, `{"slot":"7"}`, a + "," + a, `{"title":"missing"}`, strings.Replace(a, "{", `{"hide":true,`, 1), a + "," + b + ",{}," + a, `{},{},{},` + a} {
		item.Details = []byte(`{"jobs":[` + jobs + `]}`)
		deny(r, item, s, target)
		if strings.Contains(jobs, "missing") || strings.Count(jobs, a) > 1 {
			if row := r.DisplayFor("pi", item, s).Blocks[0].Rows[0]; row.Action != nil || row.Key != "" {
				t.Errorf("issued for ambiguous row: %+v", row)
			}
		}
	}
}

func TestNamedTailLargeAndIndependent(t *testing.T) {
	t.Parallel()
	tpl := compile(t, "beta", auditCard)
	u := usage(t, "c", `{"driver":["pi"],"tool":"audit","each":"details.jobs","index":".slot","live":{"turns":".turns","input":".input","output":".output"}}`)
	if tpl.Kind() != "card" || u.Kind() != "usage" {
		t.Fatal("declaration kinds")
	}
	r := toolview.New(tpl, u)
	const activity = `[{"id":"old","text":"omit"},{"id":11,"text":"new"},{"id":"same","text":"x"},{"id":"same","text":"y"},{"text":"no key"},{"id":"latest","text":"end"}]`
	cjkCount := 30000
	if os.Getenv("MOGU_STRESS") == "1" {
		cjkCount = 200000
	}
	for _, large := range []string{strings.Repeat("界", cjkCount), strings.Repeat("<&", 5500)} {
		item := view.Item{ID: "i", ToolName: "audit", Details: []byte(`{"jobs":[{"slot":2,"turns":4,"title":"first","report":"prefix` + large + `","activity":` + activity + `},{"slot":1,"title":"second","report":"ok"}]}`)}
		for _, summary := range []bool{true, false} {
			item.ToolSummary = summary
			d := r.Display("pi", item)
			wire, _ := json.Marshal(d)
			if len(wire) > 8192 || strings.Contains(string(wire), "prefix") || len(d.Detail) > 0 {
				t.Fatal("eager or oversize card")
			}
			rows := d.Blocks[0].Rows
			blocks := inspect(t, r, "pi", item, rows[0].Action)
			if !strings.HasPrefix(blocks[0].Spans[0].Text, "prefix") || !strings.HasSuffix(blocks[0].Spans[0].Text, "…") {
				t.Fatal("lost readable excerpt")
			}
			list := blocks[1]
			if list.Omitted != 1 || len(list.Rows) != 5 || list.Rows[0].Key != "11" || list.Rows[1].Key != "" || list.Rows[2].Key != "" || list.Rows[3].Key != "" || list.Rows[4].Key != "latest" || !list.Rows[4].Collapsed {
				t.Fatalf("tail: %+v", list)
			}
			blocks = inspect(t, r, "pi", item, rows[1].Action)
			if blocks[0].Spans[0].Text != "ok" {
				t.Fatal("unselected data")
			}
		}
		if l, _ := r.Usage("pi", "audit", "id", item.Details); len(l) != 2 || l[0].Turns != 4 {
			t.Fatal(l)
		}
	}
}

func TestNamedOnlySelectedWork(t *testing.T) {
	t.Parallel()
	// Evaluating the second job exceeds the work budget, not the input budget.
	card := strings.Replace(auditCard, `"kind":"text","value":{"path":".report"}`, `"kind":"list","each":".items","row":{"spans":{"count":"details.jobs","where":{"path":".slot","exists":true}},"hint":{"count":"details.large","where":{"path":".ok","exists":true}}}`, 1)
	item := view.Item{ID: "i", ToolName: "audit", Details: []byte(`{"jobs":[{"slot":1,"items":[{}]},{"slot":2,"items":[{}` + strings.Repeat(",{}", 63) + `]}],"large":[{}` + strings.Repeat(",{}", 4999) + `]}`)}
	r := toolview.New(compile(t, "card", card))
	rows := r.Display("pi", item).Blocks[0].Rows
	blocks := inspect(t, r, "pi", item, rows[0].Action)
	if len(blocks) != 1 || fixtureText(blocks[0].Rows[0].Spans) != "2" {
		t.Fatal(blocks)
	}
	if v, err := r.Named("pi", item, toolview.Scope{}, rows[1].Action.ID); err != toolview.ErrBudget || v != nil {
		t.Fatalf("budget: %v", err)
	}
}

func TestNamedWorkerColdAndHot(t *testing.T) {
	t.Parallel()
	const raw = `{"driver":["pi"],"tool":"worker","card":{"title":"Worker","blocks":[
 {"kind":"list","each":"details.tasks","max_rows":12,"row":{"key":".index","spans":{"path":".title","format":"preview"},"hint":{"last":".activities","select":".detail","format":"preview"},"meta":{"path":".status"},"on":{"click":{"view":"task","label":"Inspect task"}}}}]},
 "views":{"task":{"each":"details.tasks","key":".index","title":{"path":".title"},"blocks":[
 {"kind":"markdown","value":{"path":".report"}},{"kind":"list","each":".activities","tail":5,"row":{"key":".id","spans":{"path":".detail"},"collapsed":true}}]}}}`
	reportCount, actCount := 20000, 20
	if os.Getenv("MOGU_STRESS") == "1" {
		reportCount, actCount = 100000, 100
	}
	var tasks []string
	for i := 0; i < 12; i++ {
		tasks = append(tasks, fmt.Sprintf(`{"index":%d,"title":"Worker %d: %s","status":"running","report":"report %d: %s","activities":[%s{"id":"end","detail":"%s"}]}`, i, i, strings.Repeat("界", 100), i, strings.Repeat("<", reportCount), strings.Repeat(`{"detail":"waiting"},`, actCount), strings.Repeat("&", 120)))
	}
	item := view.Item{ID: "i", ToolName: "worker", Details: []byte(`{"tasks":[` + strings.Join(tasks, ",") + `]}`)}
	r := toolview.New(compile(t, "tools", raw))
	d := r.Display("pi", item)
	wire, _ := json.Marshal(d)
	if d == nil || len(wire) > 8192 || len(d.Blocks[0].Rows) != 12 || strings.Contains(string(wire), "report 0:") {
		t.Fatal("lost bounded summary")
	}
	for i, row := range d.Blocks[0].Rows {
		if row.Action == nil {
			t.Fatalf("missing task %d", i)
		}
		t.Run(row.Key, func(t *testing.T) {
			t.Parallel()
			hot := r.Display("pi", item)
			if hot.Blocks[0].Rows[i].Action.ID != row.Action.ID {
				t.Error("unstable action")
			}
			blocks := inspect(t, r, "pi", item, row.Action)
			if len(blocks) != 2 || !strings.HasPrefix(blocks[0].Text, fmt.Sprintf("report %d:", i)) || len(blocks[1].Rows) != 5 {
				t.Errorf("wrong task %d", i)
			}
		})
	}
}

func TestIndependentWinners(t *testing.T) {
	t.Parallel()
	const raw = `{"driver":["pi"],"tool":"audit","each":"details.jobs","index":".slot","live":{"input":".in","output":".out","turns":".turns"}}`
	u := usage(t, "beta", raw)
	otherU := usage(t, "z", strings.Replace(raw, ".turns", ".other", 1))
	winner := compile(t, "a", auditCard)
	other := compile(t, "z", strings.Replace(auditCard, `"Audit"`, `"Other"`, 1))
	item := view.Item{ID: "parent", ToolName: "audit", Details: []byte(`{"jobs":[{"slot":7,"title":"read","turns":3}]}`)}
	for _, r := range []*toolview.Registry{toolview.New(other, otherU, winner, u), toolview.New(winner, u, otherU, other)} {
		d := r.Display("pi", item)
		row := d.Blocks[0].Rows[0]
		if d.Plugin != "a" || fixtureText(row.Spans) != "read" {
			t.Fatal("wrong card winner")
		}
		inspect(t, r, "pi", item, row.Action)
		l, _ := r.Usage("pi", "audit", "id", item.Details)
		if len(l) != 1 || l[0].Turns != 3 {
			t.Fatal("coupled declarations")
		}
	}
}

func TestNamedStructuralOverflowKeepsReadableRows(t *testing.T) {
	t.Parallel()
	// Metadata alone can exceed the envelope, even with tiny native fields.
	list := `{"kind":"list","each":"details.rows","row":{"spans":{"path":"."},"blocks":[{"kind":"list","each":"details.rows","row":{"spans":{"path":"."}}}]}}`
	tpl := compile(t, "review", strings.Replace(reviewView, `{"kind":"output"}`, list, 1))
	item := view.Item{ID: "i", ToolName: "inspect", Details: []byte(`{"rows":["first"` + strings.Repeat(`,"later"`, 63) + `]}`)}
	r := toolview.New(tpl)
	blocks := inspect(t, r, "pi", item, r.Display("pi", item).Blocks[0].Action)
	if len(blocks) == 0 || len(blocks[0].Rows) == 0 || fixtureText(blocks[0].Rows[0].Spans) != "first" || len(blocks[0].Rows)+blocks[0].Omitted != 64 {
		t.Fatal("lost entire list instead of omitting overflow")
	}
}

func TestStandaloneInvalidProjections(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`"each":"details.items","index":".index","final":{"usage":[".usage"]}`,
		`"each":"details.items","index":".index","batch":[".batch"],"live":{"input":".i","output":".o","turns":".t"}`,
		`"each":"details.items","index":".index","card":{"title":"x"},"live":{"input":".i","output":".o","turns":".t"}`,
	} {
		if _, err := toolview.CompileUsage("p", []byte(`{"driver":["pi"],"tool":"inspect",`+raw+`}`)); err == nil {
			t.Error(raw)
		}
	}
}

func TestNamedButtonLabel(t *testing.T) {
	t.Parallel()
	raw := strings.Replace(reviewView, `,"label":"Read review"`, "", 1)
	r := toolview.New(compile(t, "review", raw))
	item := view.Item{ID: "p", ToolName: "inspect", Text: "review"}
	b := r.Display("pi", item).Blocks[0]
	if b.Label != "Read" || b.Action == nil || b.Action.Label != "Read" {
		t.Fatalf("button: %+v", b)
	}
	blocks := inspect(t, r, "pi", item, b.Action)
	if blocks[0].Text != "review" {
		t.Fatal(blocks)
	}
	if _, err := toolview.Compile("review", []byte(strings.Replace(raw, `"label":"Read",`, "", 1))); err == nil {
		t.Fatal("unnamed button")
	}
}

func TestNamedRejectsLegacyAndInvalidLinks(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{
		`"detail":[{"kind":"output"}]`, `"genericDetail":true`, `"usage":{"each":"details.x"}`,
	} {
		if _, err := toolview.Compile("p", []byte(strings.TrimSuffix(simple, "}")+","+bad+"}")); err == nil {
			t.Error(bad)
		}
	}
	for _, p := range [][2]string{
		{`"key":".slot",`, ""}, {`"key":".slot",`, `"collapsed":true,"key":".slot",`}, {`"view":"job"`, `"view":"bad"`}, {`"tail":5`, `"tail":65`}, {`"tail":5`, `"tail":1,"max_rows":1`},
		{`"each":"details.jobs"`, `"each":"details.other"`}, {`"key":".slot"`, `"key":"details.key"`}, {`"key":".slot"`, `"key":".other"`},
		{`"kind":"text","value":{"path":".report"}`, `"kind":"button","key":"go","on":{"click":{"label":"Go","view":"job"}}`},
	} {
		if _, err := toolview.Compile("p", []byte(strings.Replace(auditCard, p[0], p[1], 1))); err == nil {
			t.Error(p)
		}
	}
}
