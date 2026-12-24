package plugin

import (
	"slices"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"

	"github.com/yaocccc/mogu/internal/require"
)

func inlineTable(t *testing.T, L *lua.LState, expr string) *lua.LTable {
	t.Helper()
	require.NoError(t, L.DoString("return "+expr))
	v := L.Get(-1).(*lua.LTable)
	L.Pop(1)
	return v
}

func TestInlineSources(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	for _, tc := range []struct {
		expr, text string
		spans      []Span
	}{
		{`{text="**字**"}`, "**字**", nil},
		{`{text="",tone="success"}`, "", nil},
		{`{text="*x*",tone="accent"}`, "*x*", []Span{{Text: "*x*", Tone: "accent"}}},
		{`{markdown="*x*好",tone="muted"}`, "x好", []Span{{Text: "x", Italic: true, Tone: "muted"}, {Text: "好", Tone: "muted"}}},
		{`{tone="warning",spans={{text="**a**",underline=true,italic=false},{text="b",tone="default",bold=true,italic=true},{text="c",tone="success",code=true,strike=true}}}`, "**a**bc",
			[]Span{{Text: "**a**", Tone: "warning", Underline: true}, {Text: "b", Tone: "default", Bold: true, Italic: true}, {Text: "c", Tone: "success", Code: true, Strike: true}}},
	} {
		got, spans, ok := readInline(inlineTable(t, L, tc.expr), 128, false)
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
		{"``", []Span{{Text: "``"}}},
		{"` `", []Span{{Text: " ", Code: true}}},
		{"a\\*b", []Span{{Text: "a*b"}}},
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
		text, spans, ok := readInline(&obj, 8192, true)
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
		if _, _, ok := readInline(inlineTable(t, L, expr), 5, false); ok {
			t.Errorf("accepted %s", expr)
		}
	}
	for _, s := range []string{"\xff", "\x00", "\x1b", "\r", "\u0085",
		"\u202a", "\u202b", "\u202c", "\u202d", "\u202e",
		"\u2066", "\u2067", "\u2068", "\u2069"} {
		require.Thatf(t, !validText("ok"+s+"ok", 64), "validText accepted %q", s)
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
			if _, _, ok := readInline(&obj, 64, true); ok {
				t.Errorf("accepted %s=%q", key, s)
			}
		}
	}
	// Ordinary RTL text remains accepted.
	for _, safe := range []string{"مرحبا", "שלום", "hello\u202fworld"} {
		require.Thatf(t, validText(safe, 64), "validText rejected %q", safe)
	}
	// Line/paragraph separators are rejected when single-line, allowed when multiline.
	for _, sep := range []string{"\u2028", "\u2029"} {
		s := "a" + sep + "b"
		if _, ok := inlineText(lua.LString(s), 64, false); ok {
			t.Errorf("single-line inlineText accepted %q", sep)
		}
		if got, ok := inlineText(lua.LString(s), 64, true); !ok || got != s {
			t.Errorf("multiline inlineText rejected %q: %q %v", sep, got, ok)
		}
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
			if _, _, ok := readInline(&obj, 64, false); ok {
				t.Errorf("single-line readInline accepted %s=%q", key, s)
			}
			if _, _, ok := readInline(&obj, 64, true); !ok {
				t.Errorf("multiline readInline rejected %s=%q", key, s)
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
	_, _, ok := readInline(obj, 128, true)
	require.That(t, !ok, "accepted 65 spans")
	list.RawSetInt(65, lua.LNil)
	text, spans, ok := readInline(obj, 64, true)
	require.That(t, ok && len(text) == 64 && len(spans) == 64, "rejected 64 spans")
	for _, src := range []string{strings.Repeat("*", 8192), strings.Repeat("`", 8192), strings.Repeat("x~", 4096), strings.Repeat("*a*b", 32), "中\t\n"} {
		var row lua.LTable
		row.RawSetString("markdown", lua.LString(src))
		_, spans, ok := readInline(&row, len(src), true)
		if !ok || len(spans) > 64 {
			t.Errorf("bad limit at %d bytes", len(src))
		}
	}
	for _, src := range []string{strings.Repeat("*a*b", 32) + "*c*", strings.Repeat("x*", 4096)} {
		var row lua.LTable
		row.RawSetString("markdown", lua.LString(src))
		if _, _, ok := readInline(&row, 8192, true); ok {
			t.Fatal("accepted more than 64 markdown spans")
		}
	}
}

func TestPluginOpenEncodedBoundary(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	root := inlineTable(t, L, `{kind="inspector", title="Boundary",blocks={
		{kind="text",text=string.rep("a",65536)},
		{kind="text",text=string.rep("b",65536)},
		{kind="text",text=string.rep("c",65536)},
		{kind="text",text="d"},
	}}`)
	small, err := parseOpen(root)
	require.NoError(t, err)
	last := root.RawGetString("blocks").(*lua.LTable).RawGetInt(4).(*lua.LTable)
	fill := strings.Repeat("d", (256<<10)-len(small)+1)
	last.RawSetString("text", lua.LString(fill))
	body, err := parseOpen(root)
	require.That(t, err == nil && len(body) == 256<<10, len(body), err)
	last.RawSetString("text", lua.LString(fill+"d"))
	_, err = parseOpen(root)
	require.That(t, err == errBlocks, err)
}

func TestInlineOpen(t *testing.T) {
	L := lua.NewState()
	defer L.Close()
	root := inlineTable(t, L, `{kind="modal",title="Tab",blocks={{kind="text",markdown="**Status**"}}}`)
	before, err := encodePostJSON(root)
	require.NoError(t, err)
	got, err := parseOpen(root)
	require.NoError(t, err)
	after, err := encodePostJSON(root)
	require.That(t, err == nil && string(before) == string(after) && strings.Contains(got, `"bold":true`) && !strings.Contains(got, "markdown"), got, err)
}
