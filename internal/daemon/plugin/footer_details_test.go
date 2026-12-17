package plugin

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestFooterDetails(t *testing.T) {
	m, dir := newTestManager(t)
	write(t, dir, "detail.lua", `return {id="detail", setup=function(m)
		local state = "zero"
		m.command("set", function(c) state = c.args end)
		m.sidebar.register("status", {title="Status", render=function() return state end})
		m.sidebar.footer({title="Balance",render=function()
			if state == "bad" then return {{label="Partial",percent=1}} end
			return {}
		end,details=function(...)
			assert(select("#",...) == 0)
			if state == "bad" then return {{label="bad",value="\t"}} end
			if state == "hide" then return {} end
			return {{label="Credits",value=state,tone="warning",resetAt=1000}}
		end})
	end}`)
	require.NoError(t, m.Reload([]string{"detail"}))
	check := func(value string) {
		t.Helper()
		cards, got := m.SidebarSnapshot()
		want := Footer{Title: "Balance", Details: []FooterDetail{{Label: "Credits", Value: value, Tone: "warning", ResetAt: 1000}}}
		require.Thatf(t, got.equal(want) && len(cards) == 1 && cards[0].Text == value, "snapshot = %+v, %+v; want %q", cards, got, value)
		got.Details[0].Value = "mutated"
		_, again := m.SidebarSnapshot()
		require.That(t, again.equal(want), "footer snapshot aliases the published details")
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
	_, got := m.SidebarSnapshot()
	require.That(t, !got.visible(), "empty details left a visible footer")
}

func TestFooterDetailsValidation(t *testing.T) {
	m, dir := newTestManager(t)
	const source = `return {id="detail",setup=function(m)
		m.sidebar.footer({title="Title",render=function() return {} end, details=DETAILS})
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
