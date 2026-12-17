package plugin

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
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
	m, dir := newTestManager(t)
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
		waitForPluginCards(t, m, want)
	}
	wants := func(items []string, want bool) {
		t.Helper()
		got := m.WantsUsage("pi", "anthropic", items)
		require.Thatf(t, got == want, "WantsUsage(%v) = %v; want %v", items, got, want)
	}
	group := []string{"claude", "fable"}

	require.That(t, !m.WantsUsage("pi", "anthropic", nil), "wants usage without subscribers")
	// The first load already sees the filter, and the caller's map is copied.
	disabled := map[string][]UsageSource{"alpha": {claude}}
	m.SetDisabledUsage(disabled)
	disabled["alpha"][0] = fable
	require.NoError(t, m.Reload([]string{"alpha", "betaView", "plain"}))
	wait("pi/anthropic/fable=Fable,work/anthropic/claude=Claude", all)
	u, a := m.Subscriptions()
	require.Thatf(t, u && !a, "subscriptions %v %v", u, a)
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
	require.That(t, m.WantsUsage("work", "anthropic", []string{"claude"}), "filter leaked to another account")

	// A hot reload keeps the filter, and plans changes keep filtering.
	write(t, dir, "alpha.lua", strings.Replace(listPlans("alpha"), `"Plans"`, `"Reloaded"`, 1))
	require.NoError(t, m.Reload([]string{"alpha", "betaView"}))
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

	require.NoError(t, m.Reload(nil))
	wants(nil, false)
}

func TestCatalogUsageFlag(t *testing.T) {
	m, dir := newTestManager(t)
	// Tagged but disabled: flagged without executing the (broken) source.
	write(t, dir, "tagged.lua", "-- @name Tagged\n-- @usage\ninvalid lua!")
	write(t, dir, "late.lua", "-- @name Late\nlocal x = 1\n-- @usage\n")
	write(t, dir, "live.lua", listPlans("live"))
	write(t, dir, "plain.lua", `return {id="plain",setup=function(m) end}`)
	require.NoError(t, m.Reload([]string{"live", "plain"}))
	list, err := m.List([]string{"live", "plain"})
	require.NoError(t, err)
	got := make(map[string]bool)
	for _, info := range list {
		got[info.ID] = info.Usage
	}
	want := map[string]bool{"late": false, "live": true, "plain": false, "tagged": true}
	require.Thatf(t, len(got) == len(want), "list %+v", list)
	for id, usage := range want {
		require.Thatf(t, got[id] == usage, "%s usage = %v; list %+v", id, got[id], list)
	}
}

func TestCamelCaseIDs(t *testing.T) {
	for _, id := range []string{"planUsage", "quota", "devFlow", "a", "x_Y-9"} {
		err := ValidateIDs([]string{id})
		require.Thatf(t, err == nil, "%s: %v", id, err)
	}
	for _, id := range []string{"PlanUsage", "9a", "plan.usage", "plan usage", strings.Repeat("a", 33)} {
		require.Thatf(t, ValidateIDs([]string{id}) != nil, "accepted %q", id)
	}
	m, dir := newTestManager(t)
	write(t, dir, "camelCase.lua", `return {id="camelCase",setup=function(m)
		m.command("Go",function(c) c:notify("ok") end)
		m.dashboard.register("Card",{title="T",render=function() return "x" end})
	end}`)
	require.That(t, m.Reload([]string{"camelCase"}) != nil, "accepted uppercase card name")
	write(t, dir, "camelCase.lua", `return {id="camelCase",setup=function(m)
		m.command("Go",function(c) c:notify("ok") end)
		m.dashboard.register("card",{title="T",render=function() return "x" end})
	end}`)
	require.NoError(t, m.Reload([]string{"camelCase"}))
	run(t, m, "camelCase.Go", "", Result{Notify: "ok"})
	c := m.Cards()
	require.Thatf(t, len(c) == 1 && c[0].ID == "camelCase.card", "cards %+v", c)
}

func TestMigratedExamples(t *testing.T) {
	m := loadExamples(t, "quota", "plan", "devFlow", "todo")
	if !slices.Equal(m.IDs(), []string{"devFlow", "plan", "quota", "todo"}) {
		t.Fatalf("ids %v", m.IDs())
	}
	list, err := m.List(m.IDs())
	require.NoError(t, err)
	names := map[string]string{"plan": "Plan", "quota": "Quota", "todo": "Todo", "devFlow": "Dev Flow"}
	for _, info := range list {
		require.Thatf(t, info.Name == names[info.ID] && info.Description != "" && info.DescriptionZh != "", "example metadata %+v", info)
		require.Thatf(t, info.Usage == (info.ID == "quota"), "usage flag %+v", info)
	}
	got := m.BackendSubscriptions()
	require.Thatf(t, len(got) == 1 && got[0].Key == "solpi.plan" && got[0].Tool == "update_plan", "subscriptions %+v", got)
	if slices.ContainsFunc(m.Commands(), func(c string) bool { return strings.HasPrefix(c, "plan.") }) {
		t.Fatalf("commands %v", m.Commands())
	}
	for _, old := range []string{"planUsage", "planTodos", "plan_usage", "plan_todos", "devflow"} {
		if _, err := os.Stat("../../../examples/plugins/" + old + ".lua"); !os.IsNotExist(err) {
			t.Fatalf("%s.lua still present: %v", old, err)
		}
	}
}
