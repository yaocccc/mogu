package plugin

import (
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPluginSidebar(t *testing.T) {
	dir := t.TempDir()
	const src = `return {id="demo", setup=function(m)
    local text, detail = "", ""
    m.dashboard.register("status", {title="Dashboard", render=function() return detail end})
    m.sidebar.register("status", {title="Side", render=function() return text end})
    m.sidebar.register("fixed", {title="Fixed", render=function() return "one" end})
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
		if err := m.Reload(ids); err != nil {
			t.Fatal(err)
		}
	}
	fixed := Card{ID: "demo.fixed", Title: "Fixed", Text: "one"}
	check := func(text, detail string, count int32) {
		t.Helper()
		want := []Card{fixed}
		if text != "" {
			want = append(want, Card{ID: "demo.status", Title: "Side", Text: text})
		}
		if got := m.Sidebar(); !slices.EqualFunc(got, want, Card.equal) {
			t.Fatalf("sidebar: %+v, want %+v", got, want)
		}
		if got := m.Cards(); !slices.EqualFunc(got, []Card{{ID: "demo.status", Title: "Dashboard", Text: detail}}, Card.equal) {
			t.Fatalf("dashboard: %+v", got)
		}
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
	m.Emit("turn.completed", map[string]string{"backend": "pi"})
	if _, err := m.Run(t.Context(), "demo.sync", ""); err != nil {
		t.Fatal(err)
	}
	check("pi", "", 4)
	// Failure in the second area must not publish the first or return a command result.
	for _, text := range []string{limit + "!", "secret\n2\n3\n4\n5"} {
		if r, err := m.Run(t.Context(), "demo.set", text); err == nil || r != (Result{}) || strings.Contains(err.Error(), "secret") {
			t.Fatalf("bad render: %+v %v", r, err)
		}
		check("pi", "", 4)
	}
	write(t, dir, "demo.lua", strings.Replace(src, `return "one"`, `error("secret")`, 1))
	if err := m.Reload(ids); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("expected safe reload error", err)
	}
	check("pi", "", 4)
	reload(nil)
	if len(m.Cards())+len(m.Sidebar()) != 0 || changes.Load() != 5 {
		t.Fatal("unload did not clear both areas")
	}
}

func TestSidebarRegistration(t *testing.T) {
	dir := t.TempDir()
	var changes atomic.Int32
	m := New(dir, func() { changes.Add(1) })
	defer m.Close()
	load := func(body string) error {
		write(t, dir, "demo.lua", `return {id="demo",setup=function(m)
    local function add(name,title,body)
        m.sidebar.register(name,{title=title,render=function() return body end})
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
		`add("a","A",nil)`, `add("a","A",42)`, `add("a","A",string.char(27))`,
	} {
		if err := load(body); err == nil {
			t.Fatalf("accepted %s", body)
		}
	}
	if err := load(`add("a","` + strings.Repeat("x", 64) + `","ok"); m.command("late",function() add("b","B","no") end)`); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Run(t.Context(), "demo.late", ""); err == nil {
		t.Fatal("late registration")
	}
	if len(m.Cards()) != 0 || len(m.Sidebar()) != 1 || changes.Load() != 1 {
		t.Fatal("expected exactly one sidebar-only notification")
	}
}
