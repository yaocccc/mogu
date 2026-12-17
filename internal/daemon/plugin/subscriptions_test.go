package plugin

import (
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func waitForPluginCards(t *testing.T, m *Manager, want []Card) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !slices.EqualFunc(m.Cards(), want, Card.equal) {
		if time.Now().After(deadline) {
			t.Fatalf("cards %+v; want %+v", m.Cards(), want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSubscriptionSnapshots(t *testing.T) {
	m, dir := newTestManager(t)
	write(t, dir, "plain.lua", `return {id="plain",setup=function(m)
		assert(#m.usage.plans()==0 and #m.accounts.list()==0)
		m.command("late",function() m.accounts.subscribe() end)
		m.sidebar.footer({title="Static",render=function(...)
			assert(select("#",...)==0)
			return {{label="Fixed",percent=50}}
		end})
	end}`)
	write(t, dir, "acct.lua", `return {id="acct",setup=function(m)
		m.accounts.subscribe()
		local renders = 0
		m.dashboard.register("card",{title="Account",render=function()
			assert(#m.usage.plans()==0)
			renders = renders + 1
			local a = m.accounts.list()[1]
			if not a then return "empty" end
			local allowed = {instanceId=true,driver=true,provider=true,type=true,username=true}
			for k in pairs(a) do assert(allowed[k]) end
			assert(a.instanceId=="work" and a.driver=="pi" and a.provider=="custom" and a.type=="oauth")
			a.username="overwritten"
			return renders .. ":" .. (m.accounts.list()[1].username or "unknown")
		end})
		m.command("name",function(c) c:notify(m.accounts.list()[1].username) end)
	end}`)
	write(t, dir, "plans.lua", `return {id="plans",setup=function(m)
		m.usage.subscribe()
		local renders = 0
		m.dashboard.register("card",{title="Plan",render=function()
			assert(#m.accounts.list()==0)
			renders = renders + 1
			local p = m.usage.plans()[1]
			assert(p.instanceId=="work" and p.provider=="custom")
			p.label="overwritten"
			return renders .. ":" .. m.usage.plans()[1].label
		end})
	end}`)
	accounts := []Account{{InstanceID: "work", Driver: "pi", Provider: "custom", Type: "oauth"}}
	plans := []Plan{{InstanceID: "work", Provider: "custom", Label: "Weekly"}}
	m.SetAccounts(accounts)
	m.SetPlans(plans)
	plans[0].Label = "Daily"
	accounts[0].Username = "alice"
	check := func(usage, accounts bool) {
		t.Helper()
		u, a := m.Subscriptions()
		require.Thatf(t, u == usage && a == accounts, "subscriptions %v,%v; want %v,%v", u, a, usage, accounts)
	}
	require.NoError(t, m.Reload([]string{"plain"}))
	_, err := m.Run(t.Context(), "plain.late", "")
	require.That(t, err != nil, "allowed subscription outside setup")
	check(false, false)
	require.NoError(t, m.Reload([]string{"plain", "acct", "plans"}))
	check(true, true)
	wait := func(account, usage string) {
		t.Helper()
		want := []Card{{ID: "acct.card", Title: "Account", Text: account}, {ID: "plans.card", Title: "Plan", Text: usage}}
		waitForPluginCards(t, m, want)
	}
	wait("1:unknown", "1:Weekly")
	m.SetAccounts(accounts)
	wait("2:alice", "1:Weekly")
	m.SetPlans(plans)
	wait("2:alice", "2:Daily")
	for i := range 200 {
		accounts[0].Username = string(rune('A' + i%26))
		m.SetAccounts(accounts)
	}
	accounts[0].Username = "last"
	m.SetAccounts(accounts)
	run(t, m, "acct.name", "", Result{Notify: "last"})
	m.SetAccounts(nil)
	wait("empty", "2:Daily")

	write(t, dir, "acct.lua", `return {id="acct",setup=function(m) m.usage.subscribe(); error("fail") end}`)
	require.That(t, m.Reload([]string{"acct"}) != nil, "accepted failed replacement")
	check(false, true)
	require.NoError(t, m.Reload(nil))
	check(false, false)
}
