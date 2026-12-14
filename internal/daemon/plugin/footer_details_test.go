package plugin

import (
	"strings"
	"testing"
)

func TestFooterDetails(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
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
	if err := m.Reload([]string{"detail"}); err != nil {
		t.Fatal(err)
	}
	check := func(value string) {
		t.Helper()
		cards, got := m.SidebarSnapshot()
		want := Footer{Title: "Balance", Details: []FooterDetail{{Label: "Credits", Value: value, Tone: "warning", ResetAt: 1000}}}
		if !got.equal(want) || len(cards) != 1 || cards[0].Text != value {
			t.Fatalf("snapshot = %+v, %+v; want %q", cards, got, value)
		}
		got.Details[0].Value = "mutated"
		if _, again := m.SidebarSnapshot(); !again.equal(want) {
			t.Fatal("footer snapshot aliases the published details")
		}
	}
	check("zero")
	if _, err := m.Run(t.Context(), "detail.set", "one"); err != nil {
		t.Fatal(err)
	}
	check("one")
	if _, err := m.Run(t.Context(), "detail.set", "bad"); err == nil {
		t.Fatal("accepted invalid details")
	}
	check("one")
	if _, err := m.Run(t.Context(), "detail.set", "hide"); err != nil {
		t.Fatal(err)
	}
	if _, got := m.SidebarSnapshot(); got.visible() {
		t.Fatal("empty details left a visible footer")
	}
}

func TestFooterDetailsValidation(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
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
