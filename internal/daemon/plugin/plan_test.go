package plugin

import (
	"strings"
	"sync/atomic"
	"testing"
)

func TestPluginPlanPlacement(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.lua", `return {id="a", setup=function(m)
    m.plan.place(function(...) assert(select("#", ...) == 0); return "floating" end)
end}`)
	write(t, dir, "b.lua", `return {id="b", setup=function(m)
    m.plan.place(function() return "sidebar" end)
end}`)
	var changes atomic.Int32
	m := New(dir, func() { changes.Add(1) })
	defer m.Close()
	check := func(want string, n int32, ids ...string) {
		t.Helper()
		if err := m.Reload(ids); err != nil {
			t.Fatal(err)
		}
		if got := m.PlanPlacement(); got != want || changes.Load() != n {
			t.Fatalf("placement %q changes %d, want %q %d", got, changes.Load(), want, n)
		}
	}
	check("", 0)
	check("floating", 1, "b", "a")
	check("floating", 1, "a", "b")
	check("sidebar", 2, "b")
	check("", 3)
}

func TestPluginPlanValidation(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	const src = `return {id="demo", setup=function(m)
    local p = "sidebar"
    m.plan.place(function() return p end)
    m.sidebar.register("s", {title="Side", render=function() return p end})
    m.dashboard.register("d", {title="Dash", render=function() return p end})
    m.command("late", function() m.plan.place(function() return "sidebar" end) end)
    m.command("bad", function(ctx) p=ctx.args; ctx:notify("not published") end)
    m.command("sync", function() end)
    m.on("turn.completed", function() p="floating" end)
end}`
	write(t, dir, "demo.lua", src)
	ids := []string{"demo"}
	if err := m.Reload(ids); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{
		`m.plan.place("floating")`,
		`m.plan.place(function() return nil end)`,
		`m.plan.place(function() return "secret" end)`,
		`m.plan.place(function() error("secret") end)`,
		`m.plan.place(function() return "floating", "extra" end)`,
		`local f=function() return "floating" end; m.plan.place(f); m.plan.place(f)`,
	} {
		write(t, dir, "demo.lua", `return {id="demo",setup=function(m) `+code+` end}`)
		err := m.Reload(ids)
		if err == nil || strings.Contains(err.Error(), "secret") || m.PlanPlacement() != "sidebar" {
			t.Fatalf("bad reload %q: %v, placement %q", code, err, m.PlanPlacement())
		}
	}
	checkSnapshot := func(want string) {
		t.Helper()
		placement, cards, sidebar := m.PlanPlacement(), m.Cards(), m.Sidebar()
		if placement != want || len(cards) != 1 || cards[0].Text != want || len(sidebar) != 1 || sidebar[0].Text != want {
			t.Fatalf("placement %q, cards %+v, sidebar %+v; want %q throughout", placement, cards, sidebar, want)
		}
	}
	// The old VM survives failed replacements. A bad placement cannot
	// publish either type of card, or even the command's reply.
	for _, name := range []string{"demo.late", "demo.bad"} {
		r, err := m.Run(t.Context(), name, "secret")
		if err == nil || strings.Contains(err.Error(), "secret") || r != (Result{}) {
			t.Fatalf("%s: %+v %v", name, r, err)
		}
		checkSnapshot("sidebar")
	}
	m.Emit("turn.completed", nil)
	if r, err := m.Run(t.Context(), "demo.sync", ""); err != nil || r != (Result{}) {
		t.Fatalf("demo.sync: %+v %v", r, err)
	}
	checkSnapshot("floating")
}
