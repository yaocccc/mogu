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

// Check the original frame: decoding into a v2 card would discard old fields.
func checkCardActions(t *testing.T, data json.RawMessage, field string) {
	t.Helper()
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &raw))
	var cards []map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw[field], &cards))
	require.That(t, len(cards) == 1 && cards[0]["actions"] == nil && cards[0]["checklist"] == nil)
}

func TestPluginPresentationOverWire(t *testing.T) {
	t.Parallel()
	f := extensionFixture(t, "ui", []byte(`return {id="ui", description="Test", onLoad=function(m)
		m.action("open",function(c)
			c:notify(c.args)
			c:open({kind="inspector",title="Details",blocks={{kind="text",text="View action"}}})
		end)
		m.sidebar.register("item",{title="Item",render=function()
			return {{kind="list",rows={
				{key="1",spans={{text="Task",underline=true}},checked=false,on={click={label="Done",action="open",args="task"}},
				 actions={{icon="delete",label="Delete task",action="open",args="secret argument"}}}
			}}}
		end})
		m.dashboard.register("item",{title="Item",render=function()
			return {{kind="text",text="Launch",tone="accent"},
				{kind="button",label="Go",markdown="**Run**",on={click={action="open",args="button"}}},
				{kind="meter",label="Budget",percent=0,resetAt=12345,on={click={action="open",args="meter"}}}}
		end})
		m.command("show",function(c)
			c:open({kind="modal",title="Summary",blocks={{kind="tabs",tabs={{key="one",title="Tab",
				blocks={{kind="heading",markdown="**Status**"},{kind="meter",label="Load",percent=50,tone="muted"},
					{kind="list",rows={{text="Item",blocks={{kind="text",spans={{text="X",code=true},{text="Y",strike=true}}}}}}}}
			}}}}})
		end)
	end}`))
	w := f.connect(t)
	raw := callResult[json.RawMessage](w, proto.MethodDaemonInfo, nil)
	var info proto.DaemonInfo
	require.NoError(t, json.Unmarshal(raw, &info))
	for _, secret := range []string{`"args"`, `"open"`, "secret argument", `"handler"`} {
		require.That(t, !strings.Contains(string(raw), secret), "leaked action data", secret)
	}
	require.That(t, len(info.PluginSidebar) == 1 && info.PluginFooter == nil)
	checkCardActions(t, raw, "pluginSidebar")
	card := info.PluginSidebar[0]
	require.That(t, card.Text == "☐ Task" && len(card.Blocks) == 1)
	row := card.Blocks[0].Rows[0]
	require.That(t, row.Checked != nil && !*row.Checked && row.Key == "1" && row.Spans[0].Text == "Task" && row.Spans[0].Underline && row.Action.Label == "Done" && row.Actions[0].Icon == "delete" && row.Actions[0].ID != "")
	raw = callResult[json.RawMessage](w, proto.MethodDashboardSubscribe, proto.DashboardSubscribeParams{Passive: true})
	checkCardActions(t, raw, "pluginCards")
	var dash view.Dashboard
	require.NoError(t, json.Unmarshal(raw, &dash))
	require.That(t, len(dash.PluginCards) == 1 && len(dash.PluginMeters) == 0)
	card = dash.PluginCards[0]
	require.That(t, card.Text == "Launch\nRun\nBudget: 0%" && card.Blocks[0].Tone == "accent")
	button, meter := card.Blocks[1], card.Blocks[2]
	require.That(t, button.Spans[0].Text == "Run" && button.Spans[0].Bold && button.Action.Label == "Go")
	require.That(t, meter.Percent != nil && *meter.Percent == 0 && meter.ResetAt == 12345 && meter.Action.Label == "Budget")
	for _, target := range []struct{ id, want string }{{button.Action.ID, "button"}, {meter.Action.ID, "meter"}, {row.Action.ID, "task"}} {
		result := callResult[proto.PluginRunResult](w, proto.MethodPluginsAct, map[string]string{"cardId": card.ID, "actionId": target.id, "args": "forged", "command": "show"})
		require.That(t, result.Notify == target.want && result.Open != nil && result.Open.Container == "inspector" && result.Open.Title == "Details" && result.Open.Blocks[0].Text == "View action", result)
		rich := callResult[proto.PluginRunResult](w, proto.MethodPluginsAct, proto.PluginActParams{CardID: card.ID, ActionID: target.id})
		require.That(t, rich.Notify == target.want && rich.Open != nil && rich.Open.Container == "inspector" && rich.Open.Blocks[0].Text == "View action", rich)
	}
	open := callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "ui.show"}).Open
	require.That(t, open != nil && open.Container == "modal" && len(open.Blocks) == 1 && len(open.Blocks[0].Tabs) == 1)
	tab := open.Blocks[0].Tabs[0]
	require.That(t, len(tab.Blocks) == 3 && tab.Blocks[0].Spans[0].Text == "Status" && tab.Blocks[0].Spans[0].Bold &&
		tab.Blocks[1].Label == "Load" && tab.Blocks[1].Tone == "muted" && *tab.Blocks[1].Percent == 50)
	block := tab.Blocks[2].Rows[0].Blocks[0]
	require.That(t, slices.Equal(block.Spans, []view.PluginSpan{{Text: "X", Code: true}, {Text: "Y", Strike: true}}))
}

func TestPluginTodoActionsOverWire(t *testing.T) {
	t.Parallel()
	dir := pluginWireDir(t)
	code, err := os.ReadFile("../../examples/plugins/todo.lua")
	require.NoError(t, err)
	f, _, _ := standalonePluginFixture(t, dir, "todo", code)
	a, b := f.connect(t), f.connect(t)
	info := callResult[proto.DaemonInfo](a, proto.MethodDaemonInfo, nil)
	require.That(t, len(info.PluginSidebar) == 0)
	require.That(t, slices.Equal(info.PluginCommands, []string{"todo.todo", "todo.todo_clear"}), info.PluginCommands)
	for _, name := range []string{"todo.待办", "todo.done", "todo.reopen", "todo.remove", "todo.todo-clear", "todo.tasks"} {
		a.fails(proto.CodeBackend, proto.MethodPluginsRun, proto.PluginRunParams{Name: name, Args: "ignored"})
	}
	sidebar := sidebarChanges(a)
	raw := callResult[json.RawMessage](b, proto.MethodDashboardSubscribe, proto.DashboardSubscribeParams{Passive: true})
	checkCardActions(t, raw, "pluginCards")
	var dash view.Dashboard
	require.NoError(t, json.Unmarshal(raw, &dash))
	const emptyText = "No tasks. Add one with /todo <task>."
	checkEmpty := func(d view.Dashboard) {
		t.Helper()
		require.That(t, len(d.PluginCards) == 1)
		card := d.PluginCards[0]
		require.That(t, card.Title == "TODO")
		require.That(t, card.Text == emptyText && len(card.Blocks) == 2, card)
		hint, list := card.Blocks[0], card.Blocks[1]
		require.That(t, hint.Kind == "text" && len(hint.Spans) == 3 && hint.Spans[1].Code && hint.Action == nil, hint)
		require.That(t, list.Kind == "list" && len(list.Rows) == 0 && list.Action == nil, list)
	}
	checkEmpty(dash)
	a.call(proto.MethodPluginsRun, proto.PluginRunParams{Name: "todo.todo", Args: "deploy"}, nil)
	item := sidebar()[0]
	update, skip := nextDashboard(b, 0, func(d view.Dashboard) bool {
		return len(d.PluginCards) == 1 && len(d.PluginCards[0].Blocks) == 1 && len(d.PluginCards[0].Blocks[0].Rows) == 1
	})
	card := update.PluginCards[0]
	sidebarFrames := decodedWireEvents[json.RawMessage](t, a.events, proto.EventPluginSidebarChanged)
	checkCardActions(t, sidebarFrames[len(sidebarFrames)-1], "items")
	checkCardActions(t, decodedWireEvents[json.RawMessage](t, b.events, proto.EventDashboardChanged)[skip-1], "pluginCards")
	require.That(t, len(item.Blocks) == 1 && item.Blocks[0].Kind == "list" && len(item.Blocks[0].Rows) == 1 && item.Blocks[0].Rows[0].Spans[0].Text == "deploy")
	task := card.Blocks[0].Rows[0]
	require.That(t, card.Blocks[0].Kind == "list" && task.Checked != nil && !*task.Checked && card.Text == "☐ deploy")
	data, _ := json.Marshal(card)
	require.That(t, !strings.Contains(string(data), `"command"`) && !strings.Contains(string(data), `"args"`) &&
		!strings.Contains(string(data), `"complete"`) && !strings.Contains(string(data), `"remove"`) && strings.Contains(string(data), `"icon":"delete"`))
	button := func(c view.PluginCard, n int) proto.PluginActParams {
		return proto.PluginActParams{CardID: c.ID, ActionID: c.Blocks[0].Rows[n].Action.ID}
	}
	remove := func(c view.PluginCard, n int) proto.PluginActParams {
		row := c.Blocks[0].Rows[n]
		require.That(t, len(row.Actions) == 1 && row.Actions[0].ID != "" && row.Actions[0].ID != row.Action.ID)
		return proto.PluginActParams{CardID: c.ID, ActionID: row.Actions[0].ID}
	}
	r := callResult[proto.PluginRunResult](a, proto.MethodPluginsAct, button(item, 0))
	require.That(t, r == (proto.PluginRunResult{}))
	b.fails(proto.CodeBackend, proto.MethodPluginsAct, button(card, 0))
	b.fails(proto.CodeBackend, proto.MethodPluginsAct, remove(card, 0))
	finished := sidebar()[0]
	task = finished.Blocks[0].Rows[0]
	require.That(t, finished.Text == "✓ deploy" && task.Checked != nil && *task.Checked && task.Action.Label == "Mark incomplete")
	require.That(t, task.Spans[0].Tone == "dim" && !task.Spans[0].Strike)
	checked, skip := nextPluginCardText(b, skip, "✓ deploy")
	done := checked.PluginCards[0]
	task = done.Blocks[0].Rows[0]
	require.That(t, len(done.Blocks[0].Rows) == 1 && *task.Checked && task.Action.Label == "Mark incomplete" && task.Spans[0].Strike)
	b.call(proto.MethodPluginsAct, button(done, 0), nil)
	a.fails(proto.CodeBackend, proto.MethodPluginsAct, button(finished, 0))
	reopened := sidebar()[0]
	require.That(t, reopened.Text == "☐ deploy" && !*reopened.Blocks[0].Rows[0].Checked && reopened.Blocks[0].Rows[0].Action.ID != item.Blocks[0].Rows[0].Action.ID)
	open, skip := nextPluginCardText(b, skip, "☐ deploy")
	require.That(t, !*open.PluginCards[0].Blocks[0].Rows[0].Checked)
	a.call(proto.MethodPluginsAct, button(reopened, 0), nil)
	require.That(t, sidebar()[0].Text == "✓ deploy")
	a.call(proto.MethodPluginsRun, proto.PluginRunParams{Name: "todo.todo", Args: "again"}, nil)
	item = sidebar()[0]
	require.That(t, item.Text == "✓ deploy\n☐ again")
	require.NoError(t, f.s.Reload())
	a.fails(proto.CodeBackend, proto.MethodPluginsAct, button(item, 1))
	a.fails(proto.CodeBackend, proto.MethodPluginsAct, remove(item, 1))
	fresh := sidebar()[0]
	require.That(t, fresh.Text == item.Text && fresh.Blocks[0].Rows[1].Action.ID != item.Blocks[0].Rows[1].Action.ID)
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
	_, skip = nextPluginCardText(b, skip, "☐ clear me")
	b.call(proto.MethodPluginsRun, proto.PluginRunParams{Name: "todo.todo_clear"}, nil)
	require.That(t, len(sidebar()) == 0 && len(dashboardEvents(a)) == 0)
	cleared, _ := nextPluginCardText(b, skip, emptyText)
	checkEmpty(cleared)
}
