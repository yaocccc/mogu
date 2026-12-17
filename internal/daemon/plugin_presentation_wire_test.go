//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPluginPresentationOverWire(t *testing.T) {
	f := extensionFixture(t, "ui", []byte(`return {id="ui",setup=function(m)
		m.action("open",function(c) c:notify(c.args) end)
		m.sidebar.register("item",{title="Item",render=function()
			return {markdown="**Task**",checklist=true,actions={
				{spans={{text="Task",underline=true}},label="Done",checked=false,action="open",args="task",deleteAction="open"}
			}}
		end})
		local meters = {{label="Weekly",percent=80}}
		m.command("hide",function() meters = {} end)
		m.sidebar.footer({title="Footer",variant="minimal",popover="none",render=function() return meters end,
			details=function() return {{label="Day",markdown="**5**",tone="warning",resetAt=42}} end})
		m.dashboard.register("item",{title="Item",render=function()
			return {text="Launch",tone="accent",actions={{markdown="**Run**",label="Go",action="open",args="button"}}}
		end})
		m.dashboard.meters({title="Meters",variant="compact",popover="click",
			render=function() return {{label="Quota",percent=20}} end,
			details=function() return {{label="Week",spans={{text="2",tone="success"}},tone="danger"}} end})
		m.command("panel",function(c) c:panel({title="Panel",tabs={{title="Tab",
			blocks={{kind="heading",markdown="**Status**"},{kind="meter",text="Load",value=0.5,tone="muted"}},
			items={{title="Item",detail={{kind="text",spans={{text="X",code=true},{text="Y",strike=true}}}}}}
		}}}) end)
	end}`))
	w := f.connect(t)
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, len(info.PluginSidebar) == 1 && info.PluginFooter != nil)
	card := info.PluginSidebar[0]
	require.That(t, card.Checklist && card.Text == "Task" && card.Spans[0].Bold && len(card.Actions) == 1)
	row := card.Actions[0]
	require.That(t, row.Checked != nil && !*row.Checked && row.Text == "Task" && row.Spans[0].Underline && row.DeleteActionID != "")
	footer := info.PluginFooter
	require.That(t, footer.Variant == "minimal" && footer.Popover == "none" && len(footer.Meters) == 1 && len(footer.Details) == 1)
	detail := footer.Details[0]
	require.That(t, detail.Label == "Day" && detail.Value == "5" && detail.Spans[0].Bold && detail.Tone == "warning" && detail.ResetAt == 42)
	// A details-only footer has no trigger when its popover is disabled.
	callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "ui.hide"})
	require.That(t, callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).PluginFooter == nil)
	dash := callResult[view.Dashboard](w, proto.MethodDashboardSubscribe, proto.DashboardSubscribeParams{Passive: true})
	require.That(t, len(dash.PluginCards) == 1 && len(dash.PluginMeters) == 1)
	card = dash.PluginCards[0]
	require.That(t, card.Text == "Launch" && card.Spans[0].Tone == "accent" && len(card.Actions) == 1)
	row = card.Actions[0]
	require.That(t, row.Text == "Run" && row.Spans[0].Bold && row.Checked == nil && row.Label == "Go")
	result := callResult[proto.PluginRunResult](w, proto.MethodPluginsAct, proto.PluginActParams{CardID: card.ID, ActionID: row.ID})
	require.That(t, result.Notify == "button")
	group := dash.PluginMeters[0]
	require.That(t, group.Variant == "compact" && group.Popover == "click" && len(group.Details) == 1)
	detail = group.Details[0]
	require.That(t, detail.Label == "Week" && detail.Value == "2" && detail.Spans[0].Tone == "success" && detail.Tone == "danger")
	panel := callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "ui.panel"}).Panel
	require.That(t, panel != nil && len(panel.Tabs) == 1)
	tab := panel.Tabs[0]
	require.That(t, len(tab.Blocks) == 2 && tab.Blocks[0].Text == "Status" && tab.Blocks[0].Spans[0].Bold &&
		tab.Blocks[1].Text == "Load" && tab.Blocks[1].Spans[0].Tone == "muted" && tab.Blocks[1].Value == 0.5)
	block := tab.Items[0].Detail[0]
	require.That(t, block.Text == "XY" && slices.Equal(block.Spans, []view.PluginSpan{{Text: "X", Code: true}, {Text: "Y", Strike: true}}))
}

func TestPluginTodoActionsOverWire(t *testing.T) {
	dir := pluginWireDir(t)
	code, err := os.ReadFile("../../examples/plugins/todo.lua")
	require.NoError(t, err)
	f, _, _ := standalonePluginFixture(t, dir, "todo", code)
	a, b := f.connect(t), f.connect(t)
	info := callResult[proto.DaemonInfo](a, proto.MethodDaemonInfo, nil)
	require.That(t, slices.Contains(info.Features, proto.FeaturePluginActions) && len(info.PluginSidebar) == 0)
	require.That(t, slices.Equal(info.PluginCommands, []string{"todo.todo", "todo.todo_clear"}), info.PluginCommands)
	for _, name := range []string{"todo.待办", "todo.done", "todo.reopen", "todo.remove", "todo.todo-clear", "todo.tasks"} {
		a.fails(proto.CodeBackend, proto.MethodPluginsRun, proto.PluginRunParams{Name: name, Args: "ignored"})
	}
	sidebar := sidebarChanges(a)
	dash := callResult[view.Dashboard](b, proto.MethodDashboardSubscribe, proto.DashboardSubscribeParams{Passive: true})
	require.That(t, len(dash.PluginCards) == 1 && dash.PluginCards[0].Title == "TODO" && dash.PluginCards[0].Checklist && len(dash.PluginCards[0].Actions) == 0)
	a.call(proto.MethodPluginsRun, proto.PluginRunParams{Name: "todo.todo", Args: "deploy"}, nil)
	item := sidebar()[0]
	update, skip := nextDashboard(b, 0, func(d view.Dashboard) bool { return len(d.PluginCards) == 1 && len(d.PluginCards[0].Actions) == 1 })
	card := update.PluginCards[0]
	require.That(t, item.Checklist && card.Checklist && len(item.Actions) == 1 && item.Actions[0].Text == "deploy" && card.Actions[0].Checked != nil && !*card.Actions[0].Checked && card.Text == "☐ deploy")
	data, _ := json.Marshal(card)
	require.That(t, !strings.Contains(string(data), `"command"`) && !strings.Contains(string(data), `"args"`) &&
		!strings.Contains(string(data), `"action"`) && !strings.Contains(string(data), `"remove"`) && strings.Contains(string(data), `"deleteActionId"`))
	button := func(c view.PluginCard, n int) proto.PluginActParams {
		return proto.PluginActParams{CardID: c.ID, ActionID: c.Actions[n].ID}
	}
	remove := func(c view.PluginCard, n int) proto.PluginActParams {
		require.That(t, c.Actions[n].DeleteActionID != "" && c.Actions[n].DeleteActionID != c.Actions[n].ID)
		return proto.PluginActParams{CardID: c.ID, ActionID: c.Actions[n].DeleteActionID}
	}
	r := callResult[proto.PluginRunResult](a, proto.MethodPluginsAct, button(item, 0))
	require.That(t, r == (proto.PluginRunResult{}))
	b.fails(proto.CodeBackend, proto.MethodPluginsAct, button(card, 0))
	b.fails(proto.CodeBackend, proto.MethodPluginsAct, remove(card, 0))
	finished := sidebar()[0]
	require.That(t, finished.Text == "✓ deploy" && finished.Actions[0].Checked != nil && *finished.Actions[0].Checked && finished.Actions[0].CanUncheck)
	checked, skip := nextPluginCardText(b, skip, "✓ deploy")
	done := checked.PluginCards[0]
	require.That(t, done.Checklist && len(done.Actions) == 1 && *done.Actions[0].Checked && done.Actions[0].CanUncheck)
	b.call(proto.MethodPluginsAct, button(done, 0), nil)
	a.fails(proto.CodeBackend, proto.MethodPluginsAct, button(finished, 0))
	reopened := sidebar()[0]
	require.That(t, reopened.Text == "☐ deploy" && !*reopened.Actions[0].Checked && reopened.Actions[0].ID != item.Actions[0].ID)
	open, skip := nextPluginCardText(b, skip, "☐ deploy")
	require.That(t, !*open.PluginCards[0].Actions[0].Checked)
	a.call(proto.MethodPluginsAct, button(reopened, 0), nil)
	require.That(t, sidebar()[0].Text == "✓ deploy")
	a.call(proto.MethodPluginsRun, proto.PluginRunParams{Name: "todo.todo", Args: "again"}, nil)
	item = sidebar()[0]
	require.That(t, item.Text == "✓ deploy\n☐ again")
	require.NoError(t, f.s.Reload())
	a.fails(proto.CodeBackend, proto.MethodPluginsAct, button(item, 1))
	a.fails(proto.CodeBackend, proto.MethodPluginsAct, remove(item, 1))
	fresh := sidebar()[0]
	require.That(t, fresh.Text == item.Text && fresh.Actions[1].ID != item.Actions[1].ID)
	a.call(proto.MethodPluginsRun, proto.PluginRunParams{Name: "todo.todo_clear", Args: "done"}, nil)
	require.That(t, sidebar()[0].Text == "☐ again")
	last, skip := nextPluginCardText(b, skip, "☐ again")
	b.call(proto.MethodPluginsAct, remove(last.PluginCards[0], 0), nil)
	require.That(t, len(sidebar()) == 0)
	a.fails(proto.CodeBackend, proto.MethodPluginsAct, remove(fresh, 1))
	a.call(proto.MethodPluginsRun, proto.PluginRunParams{Name: "todo.todo", Args: "again"}, nil)
	replacement := sidebar()[0]
	a.call(proto.MethodPluginsAct, button(replacement, 0), nil)
	complete := sidebar()[0]
	require.That(t, complete.Text == "✓ again")
	a.call(proto.MethodPluginsAct, remove(complete, 0), nil)
	require.That(t, len(sidebar()) == 0)
	a.call(proto.MethodPluginsRun, proto.PluginRunParams{Name: "todo.todo", Args: "clear me"}, nil)
	require.That(t, sidebar()[0].Text == "☐ clear me")
	b.call(proto.MethodPluginsRun, proto.PluginRunParams{Name: "todo.todo_clear"}, nil)
	require.That(t, len(sidebar()) == 0 && len(dashboardEvents(a)) == 0)
	nextDashboard(b, skip, func(d view.Dashboard) bool {
		return len(d.PluginCards) == 1 && d.PluginCards[0].Checklist && len(d.PluginCards[0].Actions) == 0
	})
}
