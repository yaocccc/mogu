//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

const pluginExample = `return {id="example", description="View status", onLoad=function(m)
  local last = "ready"
  m.on("turn.completed", function(e)
    for key in pairs(e) do assert(key=="event" or key=="backend" or key=="logicalId") end
    last = e.event..":"..e.backend..":"..e.logicalId
  end)
  m.command("review", function(ctx)
    ctx:notify(last)
    ctx:set_editor("draft "..ctx.args)
    last = "called"
  end)
  m.sidebar.register("status", {title="Last event", render=function() return {{kind="text",text=last}} end})
end}`

func TestPluginEventsAndSidebarWithoutBodies(t *testing.T) {
	e := edgeBackendFixture(t, func(cfg *daemon.Config) {
		cfg.Plugins = []string{"missing", "example"} // isolate startup failures
		writeExamplePlugin(t, cfg.StateDir)
	})
	w := e.connect(t)
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, slices.Equal(info.PluginCommands, []string{"example.review"}), info)
	require.That(t, reflect.DeepEqual(info.PluginSidebar, []view.PluginCard{{ID: "example.status", Title: "Last event", Text: "ready", Blocks: []view.DisplayBlock{{Kind: "text", Text: "ready"}}}}), info.PluginSidebar)
	other := sidebarChanges(w)
	sidebar := sidebarChanges(e.w)
	m := openEdgePi(e)
	e.submit(m.Session, e.pi, "op", "private input", "accepted")
	want := "turn.completed:pi:" + m.LogicalID
	items := sidebar()
	require.That(t, reflect.DeepEqual(items, []view.PluginCard{{ID: "example.status", Title: "Last event", Text: want, Blocks: []view.DisplayBlock{{Kind: "text", Text: want}}}}), items)
	require.That(t, reflect.DeepEqual(other(), items), "peer missed completion")
	r := callResult[proto.PluginRunResult](e.w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "example.review", Args: "x"})
	require.That(t, r.Notify == want && r.Editor == "draft x", r)
	next := other()
	require.That(t, len(next) == 1 && next[0].Text == "called" && reflect.DeepEqual(sidebar(), next), next)
	for _, data := range decodedWireEvents[json.RawMessage](t, w.events, proto.EventPluginSidebarChanged) {
		require.That(t, !strings.Contains(string(data), "private input"), "sidebar leaked the prompt")
	}
}

func TestPluginConfigReloadAndUnload(t *testing.T) {
	dir := pluginWireDir(t)
	config := filepath.Join(dir, proto.DaemonConfigFile)
	for _, bad := range []string{`null`, `["../escape"]`, `["same","same"]`, `"name"`} {
		require.NoError(t, os.WriteFile(config, []byte(`{"plugins":`+bad+`}`), 0600))
		_, err := daemon.LoadConfig(dir)
		require.That(t, err != nil, bad)
	}
	path := filepath.Join(dir, "plugins", "example.lua")
	require.NoError(t, os.Mkdir(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, []byte(pluginExample), 0600))
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = dir })
	w := f.connect(t)
	sidebar := sidebarChanges(w)
	require.That(t, len(callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).PluginSidebar) == 0, "implicitly enabled plugin")
	enabled := []byte(`{"plugins":["example"]}`)
	require.NoError(t, os.WriteFile(config, enabled, 0600))
	require.NoError(t, f.s.Reload())
	items := sidebar()
	require.That(t, len(items) == 1 && items[0].Text == "ready", items)
	params := proto.PluginRunParams{Name: "example.review"}
	for _, invalid := range []bool{true, false} {
		if invalid {
			require.NoError(t, os.WriteFile(config, []byte(`{"plugins":["private/bad"]}`), 0600))
		} else {
			require.NoError(t, os.WriteFile(config, enabled, 0600))
			require.NoError(t, os.WriteFile(path, []byte(`error("private")`), 0600))
		}
		err := f.s.Reload()
		require.That(t, err != nil && !strings.Contains(err.Error(), "private"), err)
		result := callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, params)
		if invalid {
			items = sidebar()
			require.That(t, result.Notify == "ready" && len(items) == 1 && items[0].Text == "called", items)
		} else {
			require.That(t, result.Notify == "called", "previous VM lost its state")
		}
	}
	require.NoError(t, os.WriteFile(config, []byte(`{"plugins":[]}`), 0600))
	require.NoError(t, f.s.Reload())
	w.fails(proto.CodeBackend, proto.MethodPluginsRun, params)
	require.That(t, len(sidebar()) == 0 && len(callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).PluginSidebar) == 0, "stale plugin card")
	var lists [][]string
	for _, v := range decodedWireEvents[proto.PluginCommands](t, w.events, proto.EventPluginCommandsChanged) {
		require.That(t, v.Commands != nil, "null command list")
		lists = append(lists, v.Commands)
	}
	require.That(t, len(lists) == 2 && slices.Equal(lists[0], []string{params.Name}) && len(lists[1]) == 0, lists)
}

func writeExamplePlugin(t *testing.T, state string) {
	t.Helper()
	dir := filepath.Join(state, "plugins")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "example.lua"), []byte(pluginExample), 0600))
}

func pluginWireDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	return dir
}

func extensionFixture(t *testing.T, id string, script []byte) fixture {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", id+".lua"), script, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, proto.DaemonConfigFile), []byte(stringify(map[string][]string{"plugins": {id}})), 0600))
	return setupWith(t, "", func(c *daemon.Config) {
		c.StateDir, c.Plugins = dir, []string{id}
	})
}

// Exercise plugins without any configured backends.
func standalonePluginFixture(t *testing.T, dir, id string, code []byte) (fixture, string, string) {
	t.Helper()
	path := filepath.Join(dir, "plugins", id+".lua")
	require.NoError(t, os.Mkdir(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, code, 0600))
	config := filepath.Join(dir, proto.DaemonConfigFile)
	require.NoError(t, os.WriteFile(config, []byte(stringify(map[string][]string{"plugins": {id}})), 0600))
	f := setupWith(t, "", func(c *daemon.Config) {
		c.StateDir, c.Plugins = dir, []string{id}
		c.BackendConfigs = []daemon.BackendConfig{}
	})
	return f, path, config
}

// Each reader follows its own connection, including events received while
// waiting for a command reply. Empty replacements must be [], not null.
func sidebarChanges(w *wire) func() []view.PluginCard {
	next := pluginSidebarUpdates(w)
	return func() []view.PluginCard { return next().Items }
}

func pluginSidebarUpdates(w *wire) func() proto.PluginSidebar {
	n := len(w.events)
	return func() proto.PluginSidebar {
		w.t.Helper()
		for {
			if n == len(w.events) {
				w.read()
				continue
			}
			f := w.events[n]
			n++
			if f.Event == proto.EventPluginSidebarChanged {
				var update proto.PluginSidebar
				require.NoError(w.t, json.Unmarshal(f.Data, &update))
				require.That(w.t, update.Items != nil, string(f.Data))
				return update
			}
		}
	}
}

func TestPluginSidebarOverWire(t *testing.T) {
	const source = `return {id="notes", description="Test", onLoad=function(m)
  local text = "ready"
  m.command("set", function(ctx) text = ctx.args end)
  m.sidebar.register("note", {title="Note", render=function() return text=="" and {} or {{kind="text",text=text}} end})
end}`
	f, path, config := standalonePluginFixture(t, pluginWireDir(t), "notes", []byte(source))
	check := func(items []view.PluginCard, text string) {
		t.Helper()
		require.That(t, reflect.DeepEqual(items, []view.PluginCard{{ID: "notes.note", Title: "Note", Text: text, Blocks: []view.DisplayBlock{{Kind: "text", Text: text}}}}), items)
	}
	info := func(w *wire) []view.PluginCard {
		return callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).PluginSidebar
	}
	// Both peers receive sidebar changes without subscribing or starting a session.
	a, b := f.connect(t), f.connect(t)
	nextA, nextB := sidebarChanges(a), sidebarChanges(b)
	check(info(a), "ready")
	check(info(b), "ready")
	set := func(text string) {
		a.call(proto.MethodPluginsRun, proto.PluginRunParams{Name: "notes.set", Args: text}, nil)
	}
	set("one")
	check(nextA(), "one")
	check(nextB(), "one")
	check(info(b), "one")

	// A connection arriving during a burst sees the final value either in
	// daemon.info or in an event ordered after that reply.
	start := time.Now()
	last := strings.Repeat("x", 24)
	for i := 1; i <= len(last); i++ {
		set(last[:i])
	}
	c := f.connect(t)
	current := info(c)
	nextC := sidebarChanges(c)
	for len(current) == 1 && current[0].Text != last {
		current = nextC()
	}
	check(current, last)
	for n := 1; ; n++ {
		items := nextB()
		require.That(t, len(items) == 1, items)
		if items[0].Text == last {
			require.That(t, time.Since(start) >= time.Duration(n-1)*200*time.Millisecond, n)
			break
		}
	}
	check(info(b), last)

	// Failed reloads preserve the published list. A successful replacement
	// resets plugin state without changing the set of registered commands.
	require.NoError(t, os.WriteFile(path, []byte(`error("bad")`), 0600))
	require.That(t, f.s.Reload() != nil, "bad reload succeeded")
	check(info(b), last)
	require.NoError(t, os.WriteFile(path, []byte(source), 0600))
	require.NoError(t, f.s.Reload())
	check(nextB(), "ready")
	require.NoError(t, os.WriteFile(config, []byte(`{}`), 0600))
	require.NoError(t, f.s.Reload())
	require.That(t, len(nextB()) == 0 && len(info(b)) == 0, "stale sidebar after unload")
}

// Command local names may be Unicode; the wire still uses pluginID.command.
func TestPluginUnicodeCommandOverWire(t *testing.T) {
	dir := pluginWireDir(t)
	path := filepath.Join(dir, "plugins", "todo.lua")
	require.NoError(t, os.Mkdir(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, []byte(`return {id="todo", description="Test", onLoad=function(m)
  m.command("待办", function(ctx) ctx:notify("已记录"); ctx:set_editor("待办："..ctx.args) end)
end}`), 0600))
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = dir; c.Plugins = []string{"todo"} })
	w := f.connect(t)
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, slices.Equal(info.PluginCommands, []string{"todo.待办"}), info.PluginCommands)
	r := callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "todo.待办", Args: "买牛奶"})
	require.That(t, r.Notify == "已记录" && r.Editor == "待办：买牛奶", r)
	for _, name := range []string{"todo.待 办", "todo.待办/x", "待办"} {
		w.fails(proto.CodeBackend, proto.MethodPluginsRun, proto.PluginRunParams{Name: name})
	}
}
