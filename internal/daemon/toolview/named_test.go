package toolview_test

import (
	"encoding/json"
	"fmt"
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

func transcript(t *testing.T, plugin, raw string) *toolview.Template {
	t.Helper()
	tpl, err := toolview.CompileTranscript(plugin, []byte(raw))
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
const descriptor = `{"version":1,"id":"12345678-1234-1234-1234-123456789abc"}`
const auditRecord = `{"driver":["pi"],"tool":"audit","each":"details.jobs","index":".slot","ref":".ref","rpc":"audit.transcript"}`

func inspect(t *testing.T, r *toolview.Registry, driver string, item view.Item, action *view.DisplayAction) ([]view.DisplayBlock, *view.DisplayOpen) {
	t.Helper()
	if action == nil {
		t.Fatal("no action")
	}
	v, o, err := r.Named(driver, item, toolview.Scope{}, action.ID)
	if err != nil || v == nil || v.Container != "inspector" || v.Title == "" {
		t.Fatalf("inspector: %+v %v", v, err)
	}
	wire, err := json.Marshal(map[string]any{"open": v, "transcript": o})
	if err != nil || len(wire) > 64<<10 || strings.Contains(string(wire), "123456789abc") {
		t.Fatalf("unsafe wire: %d %v", len(wire), err)
	}
	return v.Blocks, o
}

func TestNamedIdentity(t *testing.T) {
	tpl := compile(t, "card", auditCard)
	r := toolview.New(tpl)
	s := toolview.Scope{Session: "s"}
	const a = `{"slot":7,"title":"one","report":"first"}`
	const b = `{"slot":0,"title":"two","report":"second"}`
	item := view.Item{ID: "parent", ToolName: "audit", Details: []byte(`{"jobs":[` + a + "," + b + `]}`)}
	d := r.DisplayFor("pi", item, s)
	row := d.Blocks[0].Rows[0]
	if row.Action == nil || row.Key != "7" || row.Action.Label != "Inspect" || row.Open != nil || len(d.Detail) != 0 || !d.GenericDetail {
		t.Fatalf("card: %+v", row)
	}
	target := row.Action.ID
	item.Details = []byte(`{"jobs":[` + b + "," + strings.Replace(a, "first", "updated", 1) + `]}`)
	if r.DisplayFor("pi", item, s).Blocks[0].Rows[1].Action.ID != target {
		t.Fatal("unstable target")
	}
	v, o, err := r.Named("pi", item, s, target)
	if err != nil || o != nil || v.Title != "one" || v.Blocks[0].Spans[0].Text != "updated" {
		t.Fatalf("wrong row: %+v %v", v, err)
	}
	deny := func(r *toolview.Registry, item view.Item, s toolview.Scope, id string) {
		t.Helper()
		if v, o, err := r.Named("pi", item, s, id); err != toolview.ErrTarget || v != nil || o != nil {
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
	tpl := compile(t, "beta", auditCard)
	tr := transcript(t, "z", auditRecord)
	u := usage(t, "c", `{"driver":["pi"],"tool":"audit","each":"details.jobs","index":".slot","live":{"turns":".turns","input":".input","output":".output"}}`)
	if tpl.Kind() != "card" || tr.Kind() != "transcript" || u.Kind() != "usage" || tr.SubsessionRPC() != "audit.transcript" || tpl.SubsessionRPC() != "" {
		t.Fatal("declaration kinds")
	}
	r := toolview.New(tr, tpl, u)
	const activity = `[{"id":"old","text":"omit"},{"id":11,"text":"new"},{"id":"same","text":"x"},{"id":"same","text":"y"},{"text":"no key"},{"id":"latest","text":"end"}]`
	for _, large := range []string{strings.Repeat("界", 200000), strings.Repeat("<&", 5500)} {
		item := view.Item{ID: "i", ToolName: "audit", Details: []byte(`{"jobs":[{"slot":2,"ref":` + descriptor + `,"turns":4,"title":"first","report":"prefix` + large + `","activity":` + activity + `},{"slot":1,"title":"second","report":"ok","ref":"bad"}]}`)}
		for _, summary := range []bool{true, false} {
			item.ToolSummary = summary
			d := r.Display("pi", item)
			wire, _ := json.Marshal(d)
			if len(wire) > 8192 || strings.Contains(string(wire), "prefix") || strings.Contains(string(wire), "123456789abc") || len(d.Detail) > 0 {
				t.Fatal("eager or oversize card")
			}
			rows := d.Blocks[0].Rows
			blocks, o := inspect(t, r, "pi", item, rows[0].Action)
			if o == nil || o.Task != 2 || !strings.HasPrefix(blocks[0].Spans[0].Text, "prefix") || !strings.HasSuffix(blocks[0].Spans[0].Text, "…") {
				t.Fatal("lost recording or readable excerpt")
			}
			list := blocks[1]
			if list.Omitted != 1 || len(list.Rows) != 5 || list.Rows[0].Key != "11" || list.Rows[1].Key != "" || list.Rows[2].Key != "" || list.Rows[3].Key != "" || list.Rows[4].Key != "latest" || !list.Rows[4].Collapsed {
				t.Fatalf("tail: %+v", list)
			}
			blocks, o = inspect(t, r, "pi", item, rows[1].Action)
			if o != nil || blocks[0].Spans[0].Text != "ok" {
				t.Fatal("unselected data or malformed descriptor")
			}
		}
		if l, _ := r.Usage("pi", "audit", "id", item.Details); len(l) != 2 || l[0].Turns != 4 {
			t.Fatal(l)
		}
	}
}

func TestNamedOnlySelectedWork(t *testing.T) {
	// Evaluating the second job exceeds the work budget, not the input budget.
	card := strings.Replace(auditCard, `"kind":"text","value":{"path":".report"}`, `"kind":"list","each":".items","row":{"spans":{"count":"details.jobs","where":{"path":".slot","exists":true}},"hint":{"count":"details.large","where":{"path":".ok","exists":true}}}`, 1)
	item := view.Item{ID: "i", ToolName: "audit", Details: []byte(`{"jobs":[{"slot":1,"items":[{}]},{"slot":2,"items":[{}` + strings.Repeat(",{}", 63) + `]}],"large":[{}` + strings.Repeat(",{}", 4999) + `]}`)}
	r := toolview.New(compile(t, "card", card))
	rows := r.Display("pi", item).Blocks[0].Rows
	blocks, _ := inspect(t, r, "pi", item, rows[0].Action)
	if len(blocks) != 1 || fixtureText(blocks[0].Rows[0].Spans) != "2" {
		t.Fatal(blocks)
	}
	if v, o, err := r.Named("pi", item, toolview.Scope{}, rows[1].Action.ID); err != toolview.ErrBudget || v != nil || o != nil {
		t.Fatalf("budget: %v", err)
	}
}

func TestNamedWorkerColdAndHot(t *testing.T) {
	const raw = `{"driver":["pi"],"tool":"worker","card":{"title":"Worker","blocks":[
 {"kind":"list","each":"details.tasks","max_rows":12,"row":{"key":".index","spans":{"path":".title","format":"preview"},"hint":{"last":".activities","select":".detail","format":"preview"},"meta":{"path":".status"},"on":{"click":{"view":"task","label":"Inspect task"}}}}]},
 "views":{"task":{"each":"details.tasks","key":".index","title":{"path":".title"},"blocks":[
 {"kind":"markdown","value":{"path":".report"}},{"kind":"list","each":".activities","tail":5,"row":{"key":".id","spans":{"path":".detail"},"collapsed":true}}]}}}`
	var tasks []string
	for i := 0; i < 12; i++ {
		tasks = append(tasks, fmt.Sprintf(`{"index":%d,"title":"Worker %d: %s","status":"running","report":"report %d: %s","activities":[%s{"id":"end","detail":"%s"}]}`, i, i, strings.Repeat("界", 100), i, strings.Repeat("<", 100000), strings.Repeat(`{"detail":"waiting"},`, 100), strings.Repeat("&", 120)))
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
			blocks, _ := inspect(t, r, "pi", item, row.Action)
			if len(blocks) != 2 || !strings.HasPrefix(blocks[0].Text, fmt.Sprintf("report %d:", i)) || len(blocks[1].Rows) != 5 {
				t.Errorf("wrong task %d", i)
			}
		})
	}
}

func TestIndependentWinnersAndPrivateRefs(t *testing.T) {
	const raw = `{"driver":["pi"],"tool":"audit","each":"details.jobs","index":".slot","live":{"input":".in","output":".out","turns":".turns"}}`
	u := usage(t, "beta", raw)
	otherU := usage(t, "z", strings.Replace(raw, ".turns", ".other", 1))
	tr := transcript(t, "gamma", auditRecord)
	otherT := transcript(t, "z", strings.Replace(auditRecord, "audit.transcript", "other.transcript", 1))
	card := strings.Replace(auditCard, `"spans":{"path":".title"}`, `"spans":[{"path":".ref.id"},{"path":"details","format":"json"},{"path":"details.jobs","format":"lines"},{"path":".title"}]`, 1)
	card = strings.Replace(card, `"path":".report"`, `"path":".","format":"json"`, 1)
	winner := compile(t, "a", card)
	other := compile(t, "z", auditCard)
	item := view.Item{ID: "parent", ToolName: "audit", Details: []byte(`{"jobs":[{"slot":7,"title":"read","ref":` + descriptor + `,"turns":3}]}`)}
	for _, r := range []*toolview.Registry{toolview.New(other, otherU, otherT, winner, u, tr), toolview.New(tr, winner, u, otherT, otherU, other)} {
		d := r.Display("pi", item)
		row := d.Blocks[0].Rows[0]
		if d.Plugin != "a" || fixtureText(row.Spans) != "read" {
			t.Fatal("wrong card or private reference")
		}
		_, o := inspect(t, r, "pi", item, row.Action)
		rpc, ch := r.Children("pi", "audit", item.Details)
		l, _ := r.Usage("pi", "audit", "id", item.Details)
		if !r.HasChildren("pi", "audit") || o == nil || rpc != "audit.transcript" || len(ch) != 1 || string(ch[0].Ref) != descriptor || len(l) != 1 || l[0].Turns != 3 {
			t.Fatal("coupled declarations")
		}
	}
	for _, rule := range []string{strings.Replace(auditRecord, `"rpc":`, `"when":{"path":"details.flag","eq":true},"rpc":`, 1), strings.Replace(auditRecord, ".slot", ".other", 1), strings.Replace(auditRecord, "details.jobs", "details.other", 1)} {
		r := toolview.New(other, transcript(t, "reader", rule))
		_, o := inspect(t, r, "pi", item, r.Display("pi", item).Blocks[0].Rows[0].Action)
		if o != nil {
			t.Fatalf("mismatched reader %s", rule)
		}
	}
	r := toolview.New(tr)
	if _, ch := r.Children("pi", "audit", []byte(`{"jobs":[{"slot":-1},{"slot":0}]}`)); len(ch) != 1 || ch[0].Index != 0 {
		t.Fatal("invalid child", ch)
	}
}

func TestNamedStructuralOverflowKeepsReadableRows(t *testing.T) {
	// Metadata alone can exceed the envelope, even with tiny native fields.
	list := `{"kind":"list","each":"details.rows","row":{"spans":{"path":"."},"blocks":[{"kind":"list","each":"details.rows","row":{"spans":{"path":"."}}}]}}`
	tpl := compile(t, "review", strings.Replace(reviewView, `{"kind":"output"}`, list, 1))
	item := view.Item{ID: "i", ToolName: "inspect", Details: []byte(`{"rows":["first"` + strings.Repeat(`,"later"`, 63) + `]}`)}
	r := toolview.New(tpl)
	blocks, _ := inspect(t, r, "pi", item, r.Display("pi", item).Blocks[0].Action)
	if len(blocks) == 0 || len(blocks[0].Rows) == 0 || fixtureText(blocks[0].Rows[0].Spans) != "first" || len(blocks[0].Rows)+blocks[0].Omitted != 64 {
		t.Fatal("lost entire list instead of omitting overflow")
	}
}

func TestStandaloneInvalidProjections(t *testing.T) {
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
	raw := strings.Replace(reviewView, `,"label":"Read review"`, "", 1)
	r := toolview.New(compile(t, "review", raw))
	item := view.Item{ID: "p", ToolName: "inspect", Text: "review"}
	b := r.Display("pi", item).Blocks[0]
	if b.Label != "Read" || b.Action == nil || b.Action.Label != "Read" {
		t.Fatalf("button: %+v", b)
	}
	blocks, _ := inspect(t, r, "pi", item, b.Action)
	if blocks[0].Text != "review" {
		t.Fatal(blocks)
	}
	if _, err := toolview.Compile("review", []byte(strings.Replace(raw, `"label":"Read",`, "", 1))); err == nil {
		t.Fatal("unnamed button")
	}
}

func TestNamedRejectsLegacyAndInvalidLinks(t *testing.T) {
	for _, bad := range []string{
		`"detail":[{"kind":"output"}]`, `"genericDetail":true`, `"usage":{"each":"details.x"}`, `"subsession":{"rpc":"audit.transcript"}`,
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
