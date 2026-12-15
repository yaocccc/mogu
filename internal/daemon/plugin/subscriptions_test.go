package plugin

import (
	"slices"
	"testing"
	"time"
)

func TestSubscriptionSnapshots(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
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
		if u, a := m.Subscriptions(); u != usage || a != accounts {
			t.Fatalf("subscriptions %v,%v; want %v,%v", u, a, usage, accounts)
		}
	}
	if err := m.Reload([]string{"plain"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Run(t.Context(), "plain.late", ""); err == nil {
		t.Fatal("allowed subscription outside setup")
	}
	check(false, false)
	if err := m.Reload([]string{"plain", "acct", "plans"}); err != nil {
		t.Fatal(err)
	}
	check(true, true)
	wait := func(account, usage string) {
		t.Helper()
		want := []Card{{ID: "acct.card", Title: "Account", Text: account}, {ID: "plans.card", Title: "Plan", Text: usage}}
		deadline := time.Now().Add(2 * time.Second)
		for !slices.EqualFunc(m.Cards(), want, Card.equal) {
			if time.Now().After(deadline) {
				t.Fatalf("cards %+v; want %+v", m.Cards(), want)
			}
			time.Sleep(time.Millisecond)
		}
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
	if err := m.Reload([]string{"acct"}); err == nil {
		t.Fatal("accepted failed replacement")
	}
	check(false, true)
	if err := m.Reload(nil); err != nil {
		t.Fatal(err)
	}
	check(false, false)
}
