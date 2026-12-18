package plugin

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestProjectPluginSetupAPI(t *testing.T) {
	m, dir := newTestManager(t)
	write(t, dir, "project.lua", `return {id="project", setup=function(mogu)
		local usage, footer = type(mogu.usage), type(mogu.sidebar.footer)
		mogu.command("api",function(c) c:notify("mogu.usage="..usage..", mogu.sidebar.footer="..footer) end)
		mogu.accounts.subscribe()
		mogu.dashboard.meters({title="Progress",render=function() return {{label="Tasks",percent=60}} end})
		mogu.sidebar.register("tasks",{title="Tasks",render=function() return "3 of 5 done" end})
	end}`)
	require.NoError(t, m.Reload([]string{"project"}))
	require.That(t, m.WantsAccounts(), "missing account subscription")
	_, groups := m.DashboardSnapshot()
	require.That(t, len(groups) == 1 && groups[0].equal(MeterCard{ID: "project", Title: "Progress", Meters: []Meter{{Label: "Tasks", Percent: 60}}}), groups)
	side := m.Sidebar()
	require.That(t, len(side) == 1 && side[0].Text == "3 of 5 done", side)
	result, err := m.Run(t.Context(), "project.api", "")
	require.NoError(t, err)
	require.That(t, result.Notify == "mogu.usage=nil, mogu.sidebar.footer=nil", result.Notify)
}

func TestPresentationCardsAndBindings(t *testing.T) {
	m, dir := newTestManager(t)
	write(t, dir, "ui.lua", `return {id="ui", setup=function(m)
		local tone = "accent"
		m.command("set",function(c) tone = c.args end)
		m.action("open",function(c) c:notify(c.args) end)
		m.dashboard.register("a",{title="A",render=function() return {markdown="**OK**"} end})
		m.dashboard.register("b",{title="B",render=function() return {text="OK",tone=tone} end})
		m.dashboard.register("c",{title="C",render=function() return "**literal**" end})
		m.sidebar.register("rows",{title="Rows",render=function()
			return {spans={{text="Rows",italic=true}}, actions={
				{markdown="**Button**",label="Go",action="open",args="button"},
				{spans={{text="Task",tone=tone}},checked=false,canUncheck=true,label="Done",action="open",args="task",deleteAction="open"}
			}}
		end})
	end}`)
	require.NoError(t, m.Reload([]string{"ui"}))
	cards := m.Cards()
	require.That(t, len(cards) == 3 && cards[0].Text == "OK" && cards[0].Actions == nil &&
		slices.Equal(cards[0].Spans, []Span{{Text: "OK", Bold: true}}) && cards[1].Spans[0].Tone == "accent" &&
		cards[2].Text == "**literal**" && cards[2].Spans == nil, cards)
	side := m.Sidebar()[0]
	button, task := side.Actions[0], side.Actions[1]
	require.That(t, side.Text == "Rows" && side.Spans[0].Italic && button.Text == "Button" && button.Spans[0].Bold &&
		!button.Checkable && task.Text == "Task" && task.Checkable && !task.Checked && task.CanUncheck && task.DeleteActionID != "", side)
	side.Spans[0].Italic = false
	task.Spans[0].Tone = "muted"
	again := m.Sidebar()[0]
	require.That(t, again.Spans[0].Italic && again.Actions[1].Spans[0].Tone == "accent")
	result, err := m.Act(t.Context(), side.ID, button.ID)
	require.NoError(t, err)
	require.That(t, result.Notify == "button" && again.equal(m.Sidebar()[0]))
	_, err = m.Run(t.Context(), "ui.set", "success")
	require.NoError(t, err)
	updated := m.Sidebar()[0]
	require.That(t, m.Cards()[1].Spans[0].Tone == "success" && updated.Actions[0].ID == button.ID &&
		updated.Actions[1].Spans[0].Tone == "success" && updated.Actions[1].ID != task.ID && updated.Actions[1].DeleteActionID != task.DeleteActionID)
	for _, stale := range []string{task.ID, task.DeleteActionID} {
		_, err := m.Act(t.Context(), side.ID, stale)
		require.That(t, errors.Is(err, errAction))
	}
	result, err = m.Act(t.Context(), side.ID, updated.Actions[1].ID)
	require.NoError(t, err)
	require.That(t, result.Notify == "task")
}

func TestPresentationMeterDetails(t *testing.T) {
	m, dir := newTestManager(t)
	write(t, dir, "ui.lua", `return {id="ui",setup=function(m)
		local mode = "accent"
		m.command("set",function(c) mode = c.args end)
		m.dashboard.meters({title="D",variant="compact",popover="click",render=function()
			if mode == "hide" then return {} end
			return {{label="A",percent=30}}
		end,details=function(...)
			assert(select("#",...) == 0)
			local a = {}
			for i=1,(mode == "bad" and 65 or 64) do
				a[i]={label="X",spans={{text="OK",tone=mode == "accent" and "accent" or "success"}},tone="warning",resetAt=42}
			end
			return a
		end})
	end}`)
	require.NoError(t, m.Reload([]string{"ui"}))
	check := func(tone string) {
		t.Helper()
		_, groups := m.DashboardSnapshot()
		require.That(t, len(groups) == 1 && groups[0].Variant == "compact" && groups[0].Popover == "click" && len(groups[0].Details) == 64)
		d := &groups[0].Details[0]
		require.That(t, d.Value == "OK" && d.Tone == "warning" && d.ResetAt == 42 && d.Spans[0].Tone == tone, d)
		d.Spans[0].Tone = "muted"
		d.Value = "changed"
	}
	check("accent")
	check("accent")
	_, err := m.Run(t.Context(), "ui.set", "success") // Only detail styles change.
	require.NoError(t, err)
	check("success")
	_, err = m.Run(t.Context(), "ui.set", "bad")
	require.That(t, err != nil)
	check("success")
	_, err = m.Run(t.Context(), "ui.set", "hide")
	require.NoError(t, err)
	_, groups := m.DashboardSnapshot()
	require.That(t, len(groups) == 0, "details must not unhide an empty meter card")
}

func TestPresentationMeterStyleChange(t *testing.T) {
	m, dir := newTestManager(t)
	changes := 0
	m.changed = func() { changes++ }
	write(t, dir, "ui.lua", `return {id="ui",setup=function(m)
		local bold = false
		m.command("toggle",function() bold = not bold end)
		m.dashboard.meters({title="Build",render=function() return {{label="Steps",percent=50}} end,details=function()
			return {{label="A",spans={{text="1",bold=bold}}},{label="B",value="**2**",tone="danger"}}
		end})
	end}`)
	require.NoError(t, m.Reload([]string{"ui"}))
	read := func() MeterCard {
		t.Helper()
		_, groups := m.DashboardSnapshot()
		require.That(t, len(groups) == 1 && len(groups[0].Details) == 2, groups)
		return groups[0]
	}
	card := read()
	require.That(t, card.Variant == "" && card.Popover == "")
	require.That(t, card.Details[1].Spans == nil && card.Details[1].Value == "**2**" && card.Details[1].Tone == "danger")
	card.Details[0].Spans[0].Bold = true
	original := read()
	require.That(t, !original.Details[0].Spans[0].Bold)
	before := changes
	_, err := m.Run(t.Context(), "ui.toggle", "")
	require.NoError(t, err)
	next := read()
	require.That(t, next.Details[0].Spans[0].Bold && !original.equal(next) && changes == before+1)
}

func TestPresentationValidation(t *testing.T) {
	m, dir := newTestManager(t)
	invalid := func(setup string) {
		t.Helper()
		write(t, dir, "ui.lua", `return {id="ui",setup=function(m) m.action("go",function() end) `+setup+` end}`)
		require.Thatf(t, m.Reload([]string{"ui"}) != nil, "accepted invalid presentation: %.120s", setup)
	}
	for _, spec := range []struct{ area, body string }{
		{"sidebar", `markdown="a\nb\nc\nd\ne"`},
		{"sidebar", `spans={{text="` + strings.Repeat("x", 513) + `"}}`},
		{"dashboard", `text="` + strings.Repeat("x", 2049) + `",tone="success"`},
		{"dashboard", `text="ok",markdown="ok"`},
		{"dashboard", `text="ok",actions={{markdown="` + strings.Repeat("x", 257) + `",label="Go",action="go"}}`},
		{"dashboard", `text="ok",actions={{spans={{text="\n"}},label="Go",action="go"}}`},
		{"sidebar", `text="ok",checklist=true,actions={{markdown="Go",label="Go",action="go"}}`},
	} {
		invalid(fmt.Sprintf(`m.%s.register("bad",{title="Bad",render=function() return {%s} end})`, spec.area, spec.body))
	}
	for _, opt := range []string{`variant="minimal"`, `variant=false`, `popover=""`, `popover="auto"`, `details=true`,
		`details=function() return {{label="A",markdown="OK",tone="success"}} end`,
		`details=function() return {{label="A",spans={{text="` + strings.Repeat("x", 65) + `"}}}} end`,
	} {
		invalid(fmt.Sprintf(`m.dashboard.meters({title="Bad",render=function() return {{label="A",percent=1}} end,%s})`, opt))
	}
}
