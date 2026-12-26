package plugin

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestPluginRemovedAPIs(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"plan", "backend", "accounts", "dashboard.meters"} {
		t.Run(name, func(t *testing.T) {
			m, dir := newTestManager(t)
			write(t, dir, "demo.lua", `return {id="demo", description="Test", onLoad=function(m)
				assert(m.`+name+` == nil)
			end}`)
			require.NoError(t, m.Reload([]string{"demo"}))
		})
	}
}

func TestProjectPluginOnLoadAPI(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	write(t, dir, "project.lua", `return {id="project", description="Test", onLoad=function(mogu)
		local usage, footer = type(mogu.usage), type(mogu.sidebar.footer)
		mogu.command("api",function(c) c:notify("mogu.usage="..usage..", mogu.sidebar.footer="..footer) end)
		mogu.sidebar.register("tasks",{title="Tasks",render=function() return {{kind="text",text="3 of 5 done"}} end})
	end}`)
	require.NoError(t, m.Reload([]string{"project"}))
	side := m.Sidebar()
	require.That(t, len(side) == 1 && side[0].Text == "3 of 5 done", side)
	result, err := m.Run(t.Context(), "project.api", "")
	require.NoError(t, err)
	require.That(t, result.Notify == "mogu.usage=nil, mogu.sidebar.footer=nil", result.Notify)
}

func TestPresentationCardsAndBindings(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	write(t, dir, "ui.lua", `return {id="ui", description="Test", onLoad=function(m)
		local tone = "accent"
		m.command("set",function(c) tone = c.args end)
		m.action("open",function(c) c:notify(c.args) end)
		m.dashboard.register("a",{title="A",render=function() return {{kind="line",markdown="**OK**"}} end})
		m.dashboard.register("b",{title="B",render=function() return {{kind="text",text="OK",tone=tone}} end})
		m.dashboard.register("c",{title="C",render=function() return {{kind="text",text="**literal**"}} end})
		m.sidebar.register("rows",{title="Rows",render=function()
			return {{kind="heading",spans={{text="Rows",italic=true}}}, {kind="list",rows={
				{markdown="**Button**",on={click={label="Go",action="open",args="button"}}},
				{key="task",spans={{text="Task",tone=tone}},checked=false,on={click={label="Done",action="open",args="task"}},
				 actions={{label="Delete",action="open",args="delete"}}}
			}}}
		end})
	end}`)
	require.NoError(t, m.Reload([]string{"ui"}))
	cards := m.Cards()
	require.That(t, len(cards) == 3 && cards[0].Text == "OK" && cardBlocks(t, cards[0])[0].Action == nil &&
		slices.Equal(cardBlocks(t, cards[0])[0].Spans, []Span{{Text: "OK", Bold: true}}) && cardBlocks(t, cards[1])[0].Spans[0].Tone == "accent" &&
		cards[2].Text == "**literal**" && cardBlocks(t, cards[2])[0].Spans == nil, cards)
	side := m.Sidebar()[0]
	blocks := cardBlocks(t, side)
	button, task := blocks[1].Rows[0], blocks[1].Rows[1]
	require.That(t, side.Text == "Rows\nButton\n☐ Task" && blocks[0].Spans[0].Italic && button.Spans[0].Bold && button.Checked == nil && !*task.Checked && task.Actions[0].ID != "", side)
	side.Blocks = "not shared"
	task.Spans[0].Tone = "muted"
	again := m.Sidebar()[0]
	require.That(t, cardBlocks(t, again)[0].Spans[0].Italic && cardBlocks(t, again)[1].Rows[1].Spans[0].Tone == "accent")
	result, err := m.Act(t.Context(), side.ID, button.Action.ID)
	require.NoError(t, err)
	require.That(t, result.Notify == "button" && again == m.Sidebar()[0])
	_, err = m.Run(t.Context(), "ui.set", "success")
	require.NoError(t, err)
	updated := cardBlocks(t, m.Sidebar()[0])[1].Rows
	require.That(t, cardBlocks(t, m.Cards()[1])[0].Spans[0].Tone == "success" && updated[0].Action.ID == button.Action.ID &&
		updated[1].Spans[0].Tone == "success" && updated[1].Action.ID != task.Action.ID && updated[1].Actions[0].ID != task.Actions[0].ID)
	for _, stale := range []string{task.Action.ID, task.Actions[0].ID} {
		_, err := m.Act(t.Context(), side.ID, stale)
		require.That(t, errors.Is(err, errAction))
	}
	result, err = m.Act(t.Context(), side.ID, updated[1].Action.ID)
	require.NoError(t, err)
	require.That(t, result.Notify == "task")
}

func TestPresentationValidation(t *testing.T) {
	t.Parallel()
	m, dir := newTestManager(t)
	invalid := func(onLoad string) {
		t.Helper()
		write(t, dir, "ui.lua", `return {id="ui", description="Test", onLoad=function(m) m.action("go",function() end) `+onLoad+` end}`)
		require.Thatf(t, m.Reload([]string{"ui"}) != nil, "accepted invalid presentation: %.120s", onLoad)
	}
	for _, spec := range []struct{ area, body string }{
		{"sidebar", `markdown="a\nb\nc\nd\ne"`},
		{"sidebar", `spans={{text="` + strings.Repeat("x", 513) + `"}}`},
		{"dashboard", `text="` + strings.Repeat("x", 2049) + `",tone="success"`},
		{"dashboard", `text="ok",markdown="ok"`},
		{"dashboard", `text="ok",on={click={label="Go",action="go",args="\n"}}`},
		{"sidebar", `text="ok",checklist=true,actions={{markdown="Go",label="Go",action="go"}}`},
	} {
		invalid(fmt.Sprintf(`m.%s.register("bad",{title="Bad",render=function() return {{kind="text",%s}} end})`, spec.area, spec.body))
	}
}
