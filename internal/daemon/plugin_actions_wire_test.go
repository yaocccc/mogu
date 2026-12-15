//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPluginTodoActionsOverWire(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	code, err := os.ReadFile("../../examples/plugins/todo.lua")
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "todo.lua"), code, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, proto.DaemonConfigFile), []byte(`{"plugins":["todo"]}`), 0600))
	f := setupWith(t, "", func(c *daemon.Config) {
		c.StateDir = dir
		c.Plugins = []string{"todo"}
		c.BackendConfigs = []daemon.BackendConfig{}
	})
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
	checked, skip := nextDashboard(b, skip, func(d view.Dashboard) bool {
		return len(d.PluginCards) == 1 && d.PluginCards[0].Text == "✓ deploy"
	})
	done := checked.PluginCards[0]
	require.That(t, done.Checklist && len(done.Actions) == 1 && *done.Actions[0].Checked && done.Actions[0].CanUncheck)
	b.call(proto.MethodPluginsAct, button(done, 0), nil)
	a.fails(proto.CodeBackend, proto.MethodPluginsAct, button(finished, 0))
	reopened := sidebar()[0]
	require.That(t, reopened.Text == "☐ deploy" && !*reopened.Actions[0].Checked && reopened.Actions[0].ID != item.Actions[0].ID)
	open, skip := nextDashboard(b, skip, func(d view.Dashboard) bool {
		return len(d.PluginCards) == 1 && d.PluginCards[0].Text == "☐ deploy"
	})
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
	last, skip := nextDashboard(b, skip, func(d view.Dashboard) bool {
		return len(d.PluginCards) == 1 && d.PluginCards[0].Text == "☐ again"
	})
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
