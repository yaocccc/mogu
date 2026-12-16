package plugin

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

func inlineTable(t *testing.T, L *lua.LState, expr string) *lua.LTable {
	t.Helper()
	if err := L.DoString("return " + expr); err != nil {
		t.Fatal(err)
	}
	v := L.Get(-1).(*lua.LTable)
	L.Pop(1)
	return v
}

func TestInlineSources(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	for _, tc := range []struct {
		expr, key, text string
		spans           []Span
	}{
		{`{text="**字**"}`, "text", "**字**", nil},
		{`{text="",tone="success"}`, "text", "", nil},
		{`{text="*x*",tone="accent"}`, "text", "*x*", []Span{{Text: "*x*", Tone: "accent"}}},
		{`{value="**x**",tone="warning"}`, "value", "**x**", nil},
		{`{markdown="**x**",tone="danger"}`, "value", "x", []Span{{Text: "x", Bold: true}}},
		{`{markdown="*x*好",tone="muted"}`, "text", "x好", []Span{{Text: "x", Italic: true, Tone: "muted"}, {Text: "好", Tone: "muted"}}},
		{`{tone="warning",spans={{text="**a**",underline=true,italic=false},{text="b",tone="default",bold=true,italic=true},{text="c",tone="success",code=true,strike=true}}}`, "text", "**a**bc",
			[]Span{{Text: "**a**", Tone: "warning", Underline: true}, {Text: "b", Tone: "default", Bold: true, Italic: true}, {Text: "c", Tone: "success", Code: true, Strike: true}}},
	} {
		got, spans, ok := readInline(inlineTable(t, L, tc.expr), tc.key, 128, false)
		if !ok || got != tc.text || !slices.Equal(spans, tc.spans) {
			t.Errorf("%s: %q %+v %v", tc.expr, got, spans, ok)
		}
	}
}

func TestInlineMarkdown(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want []Span
	}{
		{"", nil},
		{"甲**乙*丙***~~删~~`**字**`", []Span{{Text: "甲"}, {Text: "乙", Bold: true}, {Text: "丙", Bold: true, Italic: true}, {Text: "删", Strike: true}, {Text: "**字**", Code: true}}},
		{"*a **b** c*", []Span{{Text: "a ", Italic: true}, {Text: "b", Italic: true, Bold: true}, {Text: " c", Italic: true}}},
		{"***中***~~**x**~~", []Span{{Text: "中", Bold: true, Italic: true}, {Text: "x", Strike: true, Bold: true}}},
		{"``a`b``", []Span{{Text: "a`b", Code: true}}},
		{`\*literal\* \\ \~\~x\~\~`, []Span{{Text: `*literal* \ ~~x~~`}}},
		{"a**b `c ~d~ *", []Span{{Text: "a**b `c ~d~ *"}}},
		{"* list\n# h\n<img src=x>&amp; ![a](https://x) [b](file:///etc) {#f00} _x_", []Span{{Text: "* list\n# h\n<img src=x>&amp; ![a](https://x) [b](file:///etc) {#f00} _x_"}}},
	} {
		var obj lua.LTable
		obj.RawSetString("markdown", lua.LString(tc.src))
		text, spans, ok := readInline(&obj, "text", 8192, true)
		var plain string
		for _, s := range tc.want {
			plain += s.Text
		}
		if !ok || text != plain || !slices.Equal(spans, tc.want) {
			t.Errorf("%q: %q %+v %v", tc.src, text, spans, ok)
		}
	}
}

func TestInlineInvalid(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	for _, expr := range []string{
		`{}`, `{text=false}`, `{text="",markdown=""}`, `{text="a",spans={{text="b"}}}`, `{markdown="a",spans={}}`, `{markdown=1}`,
		`{text="a",tone=true}`, `{markdown="a",tone="red"}`, `{spans=false}`, `{spans={}}`, `{spans={"a"}}`, `{spans={{text=""}}}`,
		`{spans={{text="a"},[3]={text="c"}}}`, `{spans={{text="a"},x=true}}`, `{spans={{text="a",tone="red"}}}`,
		`{spans={{text="a",bold=1}}}`, `{spans={{text="a",url="x"}}}`, `{spans={{text="你"},{text="好"}}}`,
		`{text="你好"}`, `{markdown="**好**"}`, `{spans={{text="a\tb"}}}`, `{markdown="a\nb"}`, `{text="\t"}`,
	} {
		if _, _, ok := readInline(inlineTable(t, L, expr), "text", 5, false); ok {
			t.Errorf("accepted %s", expr)
		}
	}
	for _, s := range []string{"\xff", "\x00", "\x1b", "\r", "\u0085"} {
		for _, key := range []string{"text", "markdown", "spans"} {
			var obj lua.LTable
			if key == "spans" {
				list, item := L.NewTable(), L.NewTable()
				item.RawSetString("text", lua.LString(s))
				list.RawSetInt(1, item)
				obj.RawSetString(key, list)
			} else {
				obj.RawSetString(key, lua.LString(s))
			}
			if _, _, ok := readInline(&obj, "text", 64, true); ok {
				t.Errorf("accepted %s=%q", key, s)
			}
		}
	}
}

func TestInlineLimits(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	obj := inlineTable(t, L, `{spans={}}`)
	list := obj.RawGetString("spans").(*lua.LTable)
	item := inlineTable(t, L, `{text="a"}`)
	for i := 1; i <= 65; i++ {
		list.RawSetInt(i, item)
	}
	if _, _, ok := readInline(obj, "text", 128, true); ok {
		t.Fatal("accepted 65 spans")
	}
	list.RawSetInt(65, lua.LNil)
	if text, spans, ok := readInline(obj, "text", 64, true); !ok || len(text) != 64 || len(spans) != 64 {
		t.Fatal("rejected 64 spans")
	}
	for _, src := range []string{strings.Repeat("*", 8192), strings.Repeat("`", 8192), strings.Repeat("x~", 4096), strings.Repeat("*a*b", 32), "中\t\n"} {
		var row lua.LTable
		row.RawSetString("markdown", lua.LString(src))
		_, spans, ok := readInline(&row, "text", len(src), true)
		if !ok || len(spans) > 64 {
			t.Errorf("bad limit at %d bytes", len(src))
		}
	}
	for _, src := range []string{strings.Repeat("*a*b", 32) + "*c*", strings.Repeat("x*", 4096)} {
		var row lua.LTable
		row.RawSetString("markdown", lua.LString(src))
		if _, _, ok := readInline(&row, "text", 8192, true); ok {
			t.Fatal("accepted more than 64 markdown spans")
		}
	}
}

func TestInlinePanel(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	root := inlineTable(t, L, `{title="**literal**",tabs={{blocks={
		{kind="heading",markdown="**标题**"}, {kind="meter",text="*a*",tone="accent",value=0.25},
		{kind="table",rows={{"*a*"}}}}, items={{title="x",detail={{kind="text",spans={{text="a\n",underline=true},{text="b",tone="danger"}}}}}}}}}`)
	before, err := encodePostJSON(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := encodePanel(root)
	if err != nil {
		t.Fatal(err)
	}
	after, err := encodePostJSON(root)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("mutated input")
	}
	want := `{"title":"**literal**","tabs":[{"blocks":[{"kind":"heading","text":"标题","spans":[{"text":"标题","bold":true}]},{"kind":"meter","text":"*a*","spans":[{"text":"*a*","tone":"accent"}],"value":0.25},{"kind":"table","rows":[["*a*"]]}],"items":[{"title":"x","detail":[{"kind":"text","text":"a\nb","spans":[{"text":"a\n","underline":true},{"text":"b","tone":"danger"}]}]}]}]}`
	canonical := func(b []byte) string {
		var data any
		if err := json.Unmarshal(b, &data); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(data)
		return string(raw)
	}
	if canonical(got) != canonical([]byte(want)) {
		t.Errorf("unexpected panel: %s", got)
	}
}

func TestInlinePanelLegacy(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	obj, err := payloadTable(L, []byte(`{"unknown":{},"empty":[],"x":[true,0.01,"<x>"],"tabs":[{"blocks":[{"kind":"text","text":"**literal**"}],"items":[]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	want, err := encodePostJSON(obj)
	if err != nil {
		t.Fatal(err)
	}
	got, err := encodePanel(obj)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("legacy encoding changed: %s, %v", got, err)
	}
}

func TestInlinePanelShared(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	block := inlineTable(t, L, `{kind="text",markdown='**x**\",\"kind\":\"table'}`)
	root := inlineTable(t, L, `{tabs={{blocks={},items={{detail={}}}}}}`)
	tab := root.RawGetString("tabs").(*lua.LTable).RawGetInt(1).(*lua.LTable)
	item := tab.RawGetString("items").(*lua.LTable).RawGetInt(1).(*lua.LTable)
	tab.RawGetString("blocks").(*lua.LTable).RawSetInt(1, block)
	item.RawGetString("detail").(*lua.LTable).RawSetInt(1, block)
	root.RawSetString("other", block)
	body, err := encodePanel(root)
	if err != nil || bytes.Count(body, []byte(`"markdown":`)) != 1 || bytes.Count(body, []byte(`"bold":true`)) != 2 ||
		bytes.Count(body, []byte(`"kind":"text"`)) != 3 || bytes.Contains(body, []byte(`"kind":"table"`)) {
		t.Fatalf("shared references or injected key: %s, %v", body, err)
	}
}

func TestInlinePanelReject(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	for _, block := range []string{
		`{kind="heading",text="a",markdown="b"}`, `{kind="meter",markdown="x\ny"}`, `{kind="heading",text="x\t"}`,
		`{kind="text",spans={{text="\027"}}}`, `{kind="table",markdown="x"}`, `{kind="table",spans={{text="x"}}}`, `{kind="table",tone="accent"}`,
		`{kind="text",markdown="a",Text="b"}`, `{kind="heading",markdown="a",Spans={{text="b"}}}`, `{kind="table",Kind="text",markdown="x"}`,
		`{kind="heading",markdown=string.rep("a",257)}`, `{kind="meter",text=string.rep("a",257)}`, `{kind="text",markdown=string.rep("a",8193)}`,
	} {
		for _, expr := range []string{`{tabs={{blocks={` + block + `}}}}`, `{Tabs={{Items={{Detail={` + block + `}}}}}}`} {
			if _, err := encodePanel(inlineTable(t, L, expr)); err == nil {
				t.Errorf("accepted %s", expr)
			}
		}
	}
	var cyclic lua.LTable
	cyclic.RawSetString("self", &cyclic)
	for _, v := range []lua.LValue{&cyclic, lua.LString("x"), inlineTable(t, L, `{ignored=string.rep("a",262144)}`), inlineTable(t, L, `{tabs={[2]={}}}`)} {
		if _, err := encodePanel(v); err == nil {
			t.Error("bypassed JSON bounds")
		}
	}
}
