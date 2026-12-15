package plugin

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// listPlans renders the visible plan labels and items for one plugin.
func listPlans(id string) string {
	return `return {id="` + id + `",setup=function(m)
		m.usage.subscribe()
		m.dashboard.register("plans",{title="Plans",render=function()
			local out = {}
			for _, p in ipairs(m.usage.plans()) do
				out[#out+1] = p.instanceId .. "/" .. p.provider .. "/" .. (p.item or "-") .. "=" .. p.label
			end
			if #out == 0 then return "none" end
			local s = out[1]
			for i = 2, #out do s = s .. "," .. out[i] end
			return s
		end})
	end}`
}

func TestUsageFilterPerPlugin(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	write(t, dir, "alpha.lua", listPlans("alpha"))
	write(t, dir, "betaView.lua", listPlans("betaView"))
	write(t, dir, "plain.lua", `return {id="plain",setup=function(m) end}`)

	claude := UsageSource{"pi", "anthropic", "claude"}
	fable := UsageSource{"pi", "anthropic", "fable"}
	m.SetPlans([]Plan{
		{InstanceID: "pi", Provider: "anthropic", Label: "Claude", Item: "claude"},
		{InstanceID: "pi", Provider: "anthropic", Label: "Fable", Item: "fable"},
		{InstanceID: "work", Provider: "anthropic", Label: "Claude", Item: "claude"},
	})
	const all = "pi/anthropic/claude=Claude,pi/anthropic/fable=Fable,work/anthropic/claude=Claude"
	wait := func(alpha, beta string) {
		t.Helper()
		want := []Card{{ID: "alpha.plans", Title: "Plans", Text: alpha}, {ID: "betaView.plans", Title: "Plans", Text: beta}}
		deadline := time.Now().Add(2 * time.Second)
		for !slices.EqualFunc(m.Cards(), want, Card.equal) {
			if time.Now().After(deadline) {
				t.Fatalf("cards %+v; want %+v", m.Cards(), want)
			}
			time.Sleep(time.Millisecond)
		}
	}
	wants := func(items []string, want bool) {
		t.Helper()
		if got := m.WantsUsage("pi", "anthropic", items); got != want {
			t.Fatalf("WantsUsage(%v) = %v; want %v", items, got, want)
		}
	}
	group := []string{"claude", "fable"}

	if m.WantsUsage("pi", "anthropic", nil) {
		t.Fatal("wants usage without subscribers")
	}
	// The first load already sees the filter, and the caller's map is copied.
	disabled := map[string][]UsageSource{"alpha": {claude}}
	m.SetDisabledUsage(disabled)
	disabled["alpha"][0] = fable
	if err := m.Reload([]string{"alpha", "betaView", "plain"}); err != nil {
		t.Fatal(err)
	}
	wait("pi/anthropic/fable=Fable,work/anthropic/claude=Claude", all)
	if u, a := m.Subscriptions(); !u || a {
		t.Fatalf("subscriptions %v %v", u, a)
	}
	wants(group, true)

	// Fable alone, Claude alone: same provider group, other account untouched.
	m.SetDisabledUsage(map[string][]UsageSource{"alpha": {fable}})
	wait("pi/anthropic/claude=Claude,work/anthropic/claude=Claude", all)
	// Cross-plugin: each plugin has its own filter.
	m.SetDisabledUsage(map[string][]UsageSource{"alpha": {fable}, "betaView": {claude}})
	wait("pi/anthropic/claude=Claude,work/anthropic/claude=Claude",
		"pi/anthropic/fable=Fable,work/anthropic/claude=Claude")
	wants(group, true)
	wants([]string{"fable"}, true)

	// All closed for the group in every subscriber.
	m.SetDisabledUsage(map[string][]UsageSource{"alpha": {claude, fable}, "betaView": {claude, fable}})
	wait("work/anthropic/claude=Claude", "work/anthropic/claude=Claude")
	wants(group, false)
	wants([]string{"fable"}, false)
	wants(nil, true)
	if !m.WantsUsage("work", "anthropic", []string{"claude"}) {
		t.Fatal("filter leaked to another account")
	}

	// A hot reload keeps the filter, and plans changes keep filtering.
	write(t, dir, "alpha.lua", strings.Replace(listPlans("alpha"), `"Plans"`, `"Reloaded"`, 1))
	if err := m.Reload([]string{"alpha", "betaView"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for want := (Card{ID: "alpha.plans", Title: "Reloaded", Text: "work/anthropic/claude=Claude"}); !slices.ContainsFunc(m.Cards(), want.equal); {
		if time.Now().After(deadline) {
			t.Fatalf("cards %+v", m.Cards())
		}
		time.Sleep(time.Millisecond)
	}
	// Clearing rerenders immediately though the plan snapshot is unchanged.
	m.SetDisabledUsage(nil)
	deadline = time.Now().Add(2 * time.Second)
	for want := (Card{ID: "alpha.plans", Title: "Reloaded", Text: all}); !slices.ContainsFunc(m.Cards(), want.equal); {
		if time.Now().After(deadline) {
			t.Fatalf("cards %+v", m.Cards())
		}
		time.Sleep(time.Millisecond)
	}
	wants(group, true)

	if err := m.Reload(nil); err != nil {
		t.Fatal(err)
	}
	wants(nil, false)
}

func TestCatalogUsageFlag(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	// Tagged but disabled: flagged without executing the (broken) source.
	write(t, dir, "tagged.lua", "-- @name Tagged\n-- @usage\ninvalid lua!")
	write(t, dir, "late.lua", "-- @name Late\nlocal x = 1\n-- @usage\n")
	write(t, dir, "live.lua", listPlans("live"))
	write(t, dir, "plain.lua", `return {id="plain",setup=function(m) end}`)
	if err := m.Reload([]string{"live", "plain"}); err != nil {
		t.Fatal(err)
	}
	list, err := m.List([]string{"live", "plain"})
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]bool)
	for _, info := range list {
		got[info.ID] = info.Usage
	}
	want := map[string]bool{"late": false, "live": true, "plain": false, "tagged": true}
	if len(got) != len(want) {
		t.Fatalf("list %+v", list)
	}
	for id, usage := range want {
		if got[id] != usage {
			t.Fatalf("%s usage = %v; list %+v", id, got[id], list)
		}
	}
}

func TestCamelCaseIDs(t *testing.T) {
	for _, id := range []string{"planUsage", "quota", "devFlow", "a", "x_Y-9"} {
		if err := ValidateIDs([]string{id}); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	for _, id := range []string{"PlanUsage", "9a", "plan.usage", "plan usage", strings.Repeat("a", 33)} {
		if ValidateIDs([]string{id}) == nil {
			t.Fatalf("accepted %q", id)
		}
	}
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	write(t, dir, "camelCase.lua", `return {id="camelCase",setup=function(m)
		m.command("Go",function(c) c:notify("ok") end)
		m.dashboard.register("Card",{title="T",render=function() return "x" end})
	end}`)
	if m.Reload([]string{"camelCase"}) == nil {
		t.Fatal("accepted uppercase card name")
	}
	write(t, dir, "camelCase.lua", `return {id="camelCase",setup=function(m)
		m.command("Go",function(c) c:notify("ok") end)
		m.dashboard.register("card",{title="T",render=function() return "x" end})
	end}`)
	if err := m.Reload([]string{"camelCase"}); err != nil {
		t.Fatal(err)
	}
	run(t, m, "camelCase.Go", "", Result{Notify: "ok"})
	if c := m.Cards(); len(c) != 1 || c[0].ID != "camelCase.card" {
		t.Fatalf("cards %+v", c)
	}
}

func TestMigratedExamples(t *testing.T) {
	m := loadExamples(t, "quota", "plan", "devFlow", "todo")
	if !slices.Equal(m.IDs(), []string{"devFlow", "plan", "quota", "todo"}) {
		t.Fatalf("ids %v", m.IDs())
	}
	list, err := m.List(m.IDs())
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{"plan": "Plan", "quota": "Quota", "todo": "Todo", "devFlow": "Dev Flow"}
	for _, info := range list {
		if info.Name != names[info.ID] || info.Description == "" || info.DescriptionZh == "" {
			t.Fatalf("example metadata %+v", info)
		}
		if info.Usage != (info.ID == "quota") {
			t.Fatalf("usage flag %+v", info)
		}
	}
	if got := m.BackendSubscriptions(); len(got) != 1 || got[0].Key != "solpi.plan" || got[0].Tool != "update_plan" {
		t.Fatalf("subscriptions %+v", got)
	}
	if slices.ContainsFunc(m.Commands(), func(c string) bool { return strings.HasPrefix(c, "plan.") }) {
		t.Fatalf("commands %v", m.Commands())
	}
	for _, old := range []string{"planUsage", "planTodos", "plan_usage", "plan_todos", "devflow"} {
		if _, err := os.Stat("../../../examples/plugins/" + old + ".lua"); !os.IsNotExist(err) {
			t.Fatalf("%s.lua still present: %v", old, err)
		}
	}
}
