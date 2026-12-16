package plugin

import (
	"strings"
	"testing"
)

func TestDashboardMeterCards(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	const src = `return {id="first", setup=function(m)
		local mode = "ready"
		m.command("set",function(ctx) mode = ctx.args end)
		m.dashboard.register("state",{title="State",render=function() return mode end})
		m.dashboard.meters({title="First",titleZh="一",render=function(...)
			assert(select("#",...)==0)
			if mode=="hidden" then return {} end
			return {{label="A",percent=mode=="invalid" and -1 or 20}}
		end})
	end}`
	write(t, dir, "first.lua", src)
	write(t, dir, "second.lua", `return {id="second", setup=function(m)
		m.dashboard.meters({title="Second",render=function() return {{label="B",percent=100}} end})
	end}`)
	ids := []string{"second", "first"}
	if err := m.Reload(ids); err != nil {
		t.Fatal(err)
	}
	if usage, accounts := m.Subscriptions(); usage || accounts {
		t.Fatal("static meter cards must not request backend data")
	}
	check := func() {
		t.Helper()
		cards, groups := m.DashboardSnapshot()
		if len(cards) != 1 || cards[0].Text != "ready" || len(groups) != 2 || groups[1].ID != "second" ||
			!groups[0].equal(MeterCard{ID: "first", Title: "First", TitleZh: "一", Meters: []Meter{{Label: "A", Percent: 20}}}) {
			t.Fatalf("inconsistent Dashboard: %+v, %+v", cards, groups)
		}
		groups[0].Meters[0].Percent = 0 // snapshots must not alias manager data
	}
	check()
	if _, err := m.Run(t.Context(), "first.set", "invalid"); err == nil {
		t.Fatal("invalid meter published")
	}
	check() // even the successfully rendered text must retain the previous value
	if _, err := m.Run(t.Context(), "first.set", "hidden"); err != nil {
		t.Fatal(err)
	}
	if cards, groups := m.DashboardSnapshot(); cards[0].Text != "hidden" || len(groups) != 1 || groups[0].ID != "second" {
		t.Fatal(cards, groups)
	}
}

func TestDashboardMeterRegistration(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	const register = `m.dashboard.meters({title="Test",render=function() return {} end})`
	for _, setup := range []string{
		register + ";" + register,
		strings.Replace(register, `"Test"`, `""`, 1),
		strings.Replace(register, `return {}`, `return {{label="A",percent=1,tone="invalid"}}`, 1),
		strings.Replace(register, `return {}`, `local a={} for i=1,65 do a[i]={label="A",percent=i} end return a`, 1),
	} {
		write(t, dir, "bad.lua", `return {id="bad",setup=function(m) `+setup+` end}`)
		if err := m.Reload([]string{"bad"}); err == nil {
			t.Fatal("accepted invalid Dashboard meters", setup)
		}
	}
	write(t, dir, "late.lua", `return {id="late",setup=function(m) m.command("add",function() `+register+` end) end}`)
	if err := m.Reload([]string{"late"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Run(t.Context(), "late.add", ""); err == nil {
		t.Fatal("registered meters outside setup")
	}
}
