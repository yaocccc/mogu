package plugin

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestPresentationCardsAndBindings(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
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
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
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
	_, footer := m.SidebarSnapshot()
	require.That(t, !footer.visible())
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

func TestPresentationFooterStyleChange(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	write(t, dir, "ui.lua", `return {id="ui",setup=function(m)
		local bold = false
		m.command("toggle",function() bold = not bold end)
		m.sidebar.footer({title="F",render=function() return {} end,details=function()
			return {{label="A",spans={{text="1",bold=bold}}},{label="B",value="**2**",tone="danger"}}
		end})
	end}`)
	require.NoError(t, m.Reload([]string{"ui"}))
	_, f := m.SidebarSnapshot()
	require.That(t, f.Variant == "" && f.Popover == "" && f.Meters == nil && len(f.Details) == 2)
	require.That(t, f.Details[1].Spans == nil && f.Details[1].Value == "**2**" && f.Details[1].Tone == "danger")
	f.Details[0].Spans[0].Bold = true
	_, original := m.SidebarSnapshot()
	require.That(t, !original.Details[0].Spans[0].Bold)
	_, err := m.Run(t.Context(), "ui.toggle", "")
	require.NoError(t, err)
	_, next := m.SidebarSnapshot()
	require.That(t, next.Details[0].Spans[0].Bold && !original.equal(next))
}

func TestPresentationValidation(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, nil)
	defer m.Close()
	invalid := func(setup string) {
		t.Helper()
		write(t, dir, "ui.lua", `return {id="ui",setup=function(m) m.action("go",function() end) `+setup+` end}`)
		if err := m.Reload([]string{"ui"}); err == nil {
			t.Fatalf("accepted invalid presentation: %.120s", setup)
		}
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
	for _, api := range []string{"sidebar.footer", "dashboard.meters"} {
		badVariant := "bars"
		if api == "dashboard.meters" {
			badVariant = "minimal"
		}
		for _, opt := range []string{`variant="` + badVariant + `"`, `variant=false`, `popover=""`, `popover="auto"`, `details=true`,
			`details=function() return {{label="A",markdown="OK",tone="success"}} end`,
			`details=function() return {{label="A",spans={{text="` + strings.Repeat("x", 65) + `"}}}} end`,
		} {
			invalid(fmt.Sprintf(`m.%s({title="Bad",render=function() return {{label="A",percent=1}} end,%s})`, api, opt))
		}
	}
}
