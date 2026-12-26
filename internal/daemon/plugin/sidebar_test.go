package plugin

import (
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestPluginSidebar(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const src = `return {id="demo", description="Test", onLoad=function(m)
    local text, detail = "", ""
    m.dashboard.register("status", {title="Dashboard", render=function() return detail=="" and {} or {{kind="text",text=detail}} end})
    m.sidebar.register("status", {title="Side", render=function() return text=="" and {} or {{kind="text",text=text}} end})
    m.sidebar.register("fixed", {title="Fixed", render=function() return {{kind="text",text="one"}} end})
    m.command("set", function(ctx) text=ctx.args; detail=ctx.args; ctx:notify("updated") end)
    m.command("sync", function() end)
    m.on("turn.completed", function(e) text=e.backend end)
end}`
	write(t, dir, "demo.lua", src)
	var changes atomic.Int32
	m := New(dir, func() { changes.Add(1) })
	defer m.Close()
	ids := []string{"demo"}
	reload := func(ids []string) {
		t.Helper()
		require.NoError(t, m.Reload(ids))
	}
	expected := func(id, title, text string) Card {
		b, err := json.Marshal([]block{{Kind: "text", Text: text}})
		require.NoError(t, err)
		return Card{ID: id, Title: title, Text: text, Blocks: string(b)}
	}
	fixed := expected("demo.fixed", "Fixed", "one")
	check := func(text, detail string, count int32) {
		t.Helper()
		want := []Card{fixed}
		if text != "" {
			want = append(want, expected("demo.status", "Side", text))
		}
		got := m.Sidebar()
		require.Thatf(t, slices.Equal(got, want), "sidebar: %+v, want %+v", got, want)
		got = m.Cards()
		want = nil
		if detail != "" {
			want = []Card{expected("demo.status", "Dashboard", detail)}
		}
		require.Thatf(t, slices.Equal(got, want), "dashboard: %+v", got)
		if got := changes.Load(); got != count {
			t.Fatalf("changes: %d, want %d", got, count)
		}
	}
	reload(ids)
	m.Sidebar()[0].Text = "not cached"
	check("", "", 1)
	reload(ids) // No change to either snapshot.
	check("", "", 1)
	set := func(text string, count int32) {
		t.Helper()
		if _, err := m.Run(t.Context(), "demo.set", text); err != nil {
			t.Fatal(err)
		}
		check(text, text, count)
	}
	limit := strings.Repeat("中", 169) + "\n\n\nOK"
	set(limit, 2)
	set(limit, 2)
	set("", 3)
	// Only the sidebar changes on a turn event.
	m.emit("turn.completed", map[string]string{"backend": "pi"}, nil)
	_, err := m.Run(t.Context(), "demo.sync", "")
	require.NoError(t, err)
	check("pi", "", 4)
	// Failure in the second area must not publish the first or return a command result.
	for _, text := range []string{limit + "!", "secret\n2\n3\n4\n5"} {
		if r, err := m.Run(t.Context(), "demo.set", text); err == nil || r != (Result{}) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("bad render: %+v %v", r, err)
		}
		check("pi", "", 4)
	}
	write(t, dir, "demo.lua", strings.Replace(src, `return {{kind="text",text="one"}}`, `error("secret")`, 1))
	err = m.Reload(ids)
	require.That(t, err != nil && !strings.Contains(err.Error(), "secret"), "expected safe reload error", err)
	check("pi", "", 4)
	reload(nil)
	require.That(t, len(m.Cards())+len(m.Sidebar()) == 0 && changes.Load() == 5, "unload did not clear both areas")
}

func TestSidebarRegistration(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var changes atomic.Int32
	m := New(dir, func() { changes.Add(1) })
	defer m.Close()
	load := func(body string) error {
		write(t, dir, "demo.lua", `return {id="demo", description="Test", onLoad=function(m)
    local function add(name,title,body)
        m.sidebar.register(name,{title=title,render=function() return {{kind="text",text=body}} end})
    end
    `+body+` end}`)
		return m.Reload([]string{"demo"})
	}
	for _, body := range []string{
		`add("a","A","first"); add("a","A","second")`,
		`add("a","A",""); add("b","B",""); add("c","C","")`,
		`add("bad.name","Title","x")`, `add("a","","x")`,
		`add("a","` + strings.Repeat("x", 65) + `","x")`,
		`add("a","bad\ntitle","x")`, `add("a","bad\ttitle","x")`,
		`add("a","bad` + "\u2028" + `title","x")`, `add("a","bad` + "\u2029" + `title","x")`,
		`add("a","bad` + "\u202e" + `title","x")`, `add("a","bad` + "\u2066" + `title","x")`,
		`add("a","A",nil)`, `add("a","A",42)`, `add("a","A",string.char(27))`,
	} {
		require.Thatf(t, load(body) != nil, "accepted %s", body)
	}
	require.NoError(t, load(`add("a","`+strings.Repeat("x", 64)+`","ok"); m.command("late",function() add("b","B","no") end)`))
	_, err := m.Run(t.Context(), "demo.late", "")
	require.That(t, err != nil, "late registration")
	require.That(t, len(m.Cards()) == 0 && len(m.Sidebar()) == 1 && changes.Load() == 1, "expected exactly one sidebar-only notification")
}
