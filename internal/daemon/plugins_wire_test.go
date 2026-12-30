//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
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
end}`

func TestPluginEventsWithoutBodies(t *testing.T) {
	e := edgeBackendFixture(t, func(cfg *daemon.Config) {
		cfg.Plugins = []string{"missing", "example"} // isolate startup failures
		writeExamplePlugin(t, cfg.StateDir)
	})
	w := e.connect(t)
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, slices.Equal(info.PluginCommands, []string{"example.review"}), info)
	m := openEdgePi(e)
	e.submit(m.Session, e.pi, "op", "private input", "accepted")
	e.await(t, "op", "completed")
	want := "turn.completed:pi:" + m.LogicalID
	r := callResult[proto.PluginRunResult](e.w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "example.review", Args: "x"})
	require.That(t, r.Notify == want && r.Editor == "draft x", r)
	r = callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "example.review"})
	require.That(t, r.Notify == "called" && r.Editor == "draft ", r)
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
	require.That(t, len(callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).PluginCommands) == 0, "implicitly enabled plugin")
	enabled := []byte(`{"plugins":["example"]}`)
	require.NoError(t, os.WriteFile(config, enabled, 0600))
	require.NoError(t, f.s.Reload())
	require.That(t, slices.Equal(callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).PluginCommands, []string{"example.review"}), "missing command after reload")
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
			require.That(t, result.Notify == "ready", result)
		} else {
			require.That(t, result.Notify == "called", "previous VM lost its state")
		}
	}
	require.NoError(t, os.WriteFile(config, []byte(`{"plugins":[]}`), 0600))
	require.NoError(t, f.s.Reload())
	w.fails(proto.CodeBackend, proto.MethodPluginsRun, params)
	require.That(t, len(callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).PluginCommands) == 0, "stale plugin command")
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

// Command local names may be Unicode; the wire still uses pluginID.command.
func TestPluginUnicodeCommandOverWire(t *testing.T) {
	dir := pluginWireDir(t)
	path := filepath.Join(dir, "plugins", "notes.lua")
	require.NoError(t, os.Mkdir(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, []byte(`return {id="notes", description="Test", onLoad=function(m)
  m.command("待办", function(ctx) ctx:notify("已记录"); ctx:set_editor("待办："..ctx.args) end)
end}`), 0600))
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = dir; c.Plugins = []string{"notes"} })
	w := f.connect(t)
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, slices.Equal(info.PluginCommands, []string{"notes.待办"}), info.PluginCommands)
	r := callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "notes.待办", Args: "买牛奶"})
	require.That(t, r.Notify == "已记录" && r.Editor == "待办：买牛奶", r)
	for _, name := range []string{"notes.待 办", "notes.待办/x", "待办"} {
		w.fails(proto.CodeBackend, proto.MethodPluginsRun, proto.PluginRunParams{Name: name})
	}
}
