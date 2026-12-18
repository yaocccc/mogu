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
		assert(#m.accounts.list()==0)
		m.command("late",function() m.accounts.subscribe() end)
		local renders = 0
		m.dashboard.register("card",{title="Static",render=function(...)
			assert(select("#",...)==0 and #m.accounts.list()==0)
			renders = renders + 1
			return tostring(renders)
		end})
	end}`)
	write(t, dir, "acct.lua", `return {id="acct",setup=function(m)
		m.accounts.subscribe()
		local renders = 0
		m.dashboard.register("card",{title="Account",render=function()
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
	accounts := []Account{{InstanceID: "work", Driver: "pi", Provider: "custom", Type: "oauth"}}
	m.SetAccounts(accounts)
	accounts[0].Username = "alice"
	require.NoError(t, m.Reload([]string{"plain"}))
	_, err := m.Run(t.Context(), "plain.late", "")
	require.That(t, err != nil, "allowed subscription outside setup")
	require.That(t, !m.WantsAccounts(), "late subscription persisted")
	require.NoError(t, m.Reload([]string{"plain", "acct"}))
	require.That(t, m.WantsAccounts(), "missing account subscription")
	wait := func(account string) {
		t.Helper()
		waitForPluginCards(t, m, []Card{
			{ID: "acct.card", Title: "Account", Text: account},
			{ID: "plain.card", Title: "Static", Text: "1"},
		})
	}
	wait("1:unknown")
	m.SetAccounts(accounts)
	wait("2:alice")
	for i := range 200 {
		accounts[0].Username = string(rune('A' + i%26))
		m.SetAccounts(accounts)
	}
	accounts[0].Username = "last"
	m.SetAccounts(accounts)
	run(t, m, "acct.name", "", Result{Notify: "last"})
	m.SetAccounts(nil)
	wait("empty")

	write(t, dir, "acct.lua", `return {id="acct",setup=function(m) error("fail") end}`)
	require.That(t, m.Reload([]string{"acct"}) != nil, "accepted failed replacement")
	require.That(t, m.WantsAccounts(), "failed reload dropped the live subscription")
	m.SetAccounts(accounts)
	run(t, m, "acct.name", "", Result{Notify: "last"})
	require.NoError(t, m.Reload(nil))
	require.That(t, !m.WantsAccounts(), "subscription survived unload")
}

func TestAccountUpdateDuringEnable(t *testing.T) {
	m, dir := newTestManager(t)
	write(t, dir, "acct.lua", `return {id="acct",setup=function(m)
		m.accounts.subscribe()
		assert(m.accounts.list()[1].username=="before")
		m.dashboard.register("card",{title="Account",render=function()
			return m.accounts.list()[1].username
		end})
	end}`)
	m.SetAccounts([]Account{{Username: "before"}})
	require.NoError(t, m.SetEnabled("acct", true, func() error {
		// Staging has finished but the new VM is not yet published.
		m.SetAccounts([]Account{{Username: "after"}})
		return nil
	}))
	waitForPluginCards(t, m, []Card{{ID: "acct.card", Title: "Account", Text: "after"}})
}
