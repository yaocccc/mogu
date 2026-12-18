package plugin

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestDashboardMeterCards(t *testing.T) {
	m, dir := newTestManager(t)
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
	require.NoError(t, m.Reload(ids))
	require.That(t, !m.WantsAccounts(), "static meter cards must not request backend data")
	check := func() {
		t.Helper()
		cards, groups := m.DashboardSnapshot()
		require.Thatf(t, len(cards) == 1 && cards[0].Text == "ready" && len(groups) == 2 && groups[1].ID == "second" && groups[0].equal(MeterCard{ID: "first", Title: "First", TitleZh: "一", Meters: []Meter{{Label: "A", Percent: 20}}}), "inconsistent Dashboard: %+v, %+v", cards, groups)
		groups[0].Meters[0].Percent = 0 // snapshots must not alias manager data
	}
	check()
	_, err := m.Run(t.Context(), "first.set", "invalid")
	require.That(t, err != nil, "invalid meter published")
	check() // even the successfully rendered text must retain the previous value
	_, err = m.Run(t.Context(), "first.set", "hidden")
	require.NoError(t, err)
	cards, groups := m.DashboardSnapshot()
	require.That(t, cards[0].Text == "hidden" && len(groups) == 1 && groups[0].ID == "second", cards, groups)
}

func TestDashboardMeterRegistration(t *testing.T) {
	m, dir := newTestManager(t)
	const register = `m.dashboard.meters({title="Test",render=function() return {} end})`
	for _, setup := range []string{
		register + ";" + register,
		strings.Replace(register, `"Test"`, `""`, 1),
		strings.Replace(register, `return {}`, `return {{label="A",percent=1,tone="invalid"}}`, 1),
		strings.Replace(register, `return {}`, `local a={} for i=1,65 do a[i]={label="A",percent=i} end return a`, 1),
	} {
		write(t, dir, "bad.lua", `return {id="bad",setup=function(m) `+setup+` end}`)
		require.That(t, m.Reload([]string{"bad"}) != nil, "accepted invalid Dashboard meters", setup)
	}
	write(t, dir, "late.lua", `return {id="late",setup=function(m) m.command("add",function() `+register+` end) end}`)
	require.NoError(t, m.Reload([]string{"late"}))
	_, err := m.Run(t.Context(), "late.add", "")
	require.That(t, err != nil, "registered meters outside setup")
}

func TestDashboardMeterValidation(t *testing.T) {
	m, dir := newTestManager(t)
	const src = `return {id="build", setup=function(m)
		m.command("status",function(c) c:notify("ready") end)
		m.dashboard.meters({title="Build",variant="bars",popover="hover",render=function()
			return {{label="Steps",short="S",percent=42,tone="warning",resetAt=1000}}
		end})
	end}`
	write(t, dir, "build.lua", src)
	require.NoError(t, m.Reload([]string{"build"}))
	want := MeterCard{ID: "build", Title: "Build", Variant: "bars", Popover: "hover",
		Meters: []Meter{{Label: "Steps", Short: "S", Percent: 42, Tone: "warning", ResetAt: 1000}}}
	for _, result := range []string{
		`nil`, `{}, {}`, `{bad=1}`, `{[2]={label="x",percent=1}}`,
		`{{label="secret\n",percent=3}}`, `{{label="x",percent=0/0}}`,
		`{{label="x",percent=101}}`, `{{label="x",percent=-1}}`,
		`{{label="x",percent=0,tone="red"}}`, `{{label="x",percent=0,resetAt=0.5}}`,
		`{` + strings.Repeat(`{label="x",percent=1},`, 65) + `}`,
	} {
		write(t, dir, "build.lua", strings.Replace(src, `{{label="Steps",short="S",percent=42,tone="warning",resetAt=1000}}`, result, 1))
		err := m.ReloadOne("build")
		require.Thatf(t, err != nil && !strings.Contains(err.Error(), "secret"), "invalid result %s: %v", result, err)
		_, groups := m.DashboardSnapshot()
		require.That(t, len(groups) == 1 && groups[0].equal(want), "lost previous meter card", groups)
	}
	run(t, m, "build.status", "", Result{Notify: "ready"})
}

func TestDashboardMeterDetails(t *testing.T) {
	m, dir := newTestManager(t)
	write(t, dir, "detail.lua", `return {id="detail", setup=function(m)
		local state = "zero"
		m.command("set", function(c) state = c.args end)
		m.dashboard.register("status", {title="Status", render=function() return state end})
		m.dashboard.meters({title="Build",popover="none",render=function()
			if state == "bad" then return {{label="Partial",percent=1}} end
			if state == "hide" then return {} end
			return {{label="Steps",percent=50}}
		end,details=function(...)
			assert(select("#",...) == 0)
			if state == "bad" then return {{label="bad",value="\t"}} end
			if state == "hide" then return {} end
			return {{label="Stage",value=state,tone="warning",resetAt=1000}}
		end})
	end}`)
	require.NoError(t, m.Reload([]string{"detail"}))
	check := func(value string) {
		t.Helper()
		cards, groups := m.DashboardSnapshot()
		want := MeterCard{ID: "detail", Title: "Build", Popover: "none", Meters: []Meter{{Label: "Steps", Percent: 50}}, Details: []MeterDetail{{Label: "Stage", Value: value, Tone: "warning", ResetAt: 1000}}}
		require.Thatf(t, len(groups) == 1 && groups[0].equal(want) && len(cards) == 1 && cards[0].Text == value, "snapshot = %+v, %+v; want %q", cards, groups, value)
		groups[0].Details[0].Value = "mutated"
		_, again := m.DashboardSnapshot()
		require.That(t, len(again) == 1 && again[0].equal(want), "meter snapshot aliases the published details")
	}
	check("zero")
	_, err := m.Run(t.Context(), "detail.set", "one")
	require.NoError(t, err)
	check("one")
	_, err = m.Run(t.Context(), "detail.set", "bad")
	require.That(t, err != nil, "accepted invalid details")
	check("one")
	_, err = m.Run(t.Context(), "detail.set", "hide")
	require.NoError(t, err)
	cards, groups := m.DashboardSnapshot()
	require.That(t, len(cards) == 1 && cards[0].Text == "hide" && len(groups) == 0, cards, groups)
}

func TestDashboardMeterDetailsValidation(t *testing.T) {
	m, dir := newTestManager(t)
	const source = `return {id="detail",setup=function(m)
		m.dashboard.meters({title="Title",render=function() return {{label="Steps",percent=50}} end, details=DETAILS})
	end}`
	for _, bad := range []string{
		`false`, `function() error("bad") end`, `function() return {}, {} end`, `function() return nil end`,
		`function() return {[2]={label="X",value="1"}} end`,
		`function() local a={} for i=1,65 do a[i]={label="X",value="1"} end return a end`,
		`function() return {{label="",value="1"}} end`, `function() return {{label="X",value=""}} end`,
		`function() return {{label="X",value=1}} end`, `function() return {{label="X",value="1\n"}} end`,
		`function() return {{label="X",value="` + strings.Repeat("a", 65) + `"}} end`,
		`function() return {{label="` + strings.Repeat("a", 129) + `",value="1"}} end`,
		`function() return {{label="X",value="1",tone="red"}} end`,
		`function() return {{label="X",value="1",resetAt=0.5}} end`,
	} {
		write(t, dir, "detail.lua", strings.Replace(source, "DETAILS", bad, 1))
		if err := m.Reload([]string{"detail"}); err == nil {
			t.Errorf("accepted details %s", bad)
		}
	}
}
