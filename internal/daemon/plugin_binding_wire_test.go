//go:build linux

package daemon_test

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPluginBindingOverWire(t *testing.T) {
	dir := pluginWireDir(t)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	write := func(id, extra string) {
		t.Helper()
		source := `return {id="` + id + `", description="Test", onLoad=function(m)
			local calls=0
			m.bind("header.ctx_stat",{command="show"})
			m.command("show",function(c) calls=calls+1; c:open({kind="inspector",title="Calls",blocks={{kind="text",text=tostring(calls)}}}) end)
			m.command("other",function(c) calls=calls+10 end)
			m.command("count",function(c) c:notify(tostring(calls)) end)
			` + extra + `
		end}`
		require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", id+".lua"), []byte(source), 0600))
	}
	write("z", "")
	write("a", "")
	require.NoError(t, os.WriteFile(filepath.Join(dir, proto.DaemonConfigFile), []byte(`{"plugins":["z","a"]}`), 0600))
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir, c.Plugins = dir, []string{"z", "a"} })
	w, observer := f.connect(t), f.connect(t)
	registry := func(want string, changed bool) proto.PluginBinding {
		t.Helper()
		info := callResult[proto.DaemonInfo](observer, proto.MethodDaemonInfo, nil)
		b := info.PluginBindings["header.ctx_stat"]
		require.That(t, b.Command == want && (b.ID != "") == (want != "") && (want == "" || slices.Contains(info.PluginCommands, want)), info)
		events := decodedWireEvents[proto.PluginCommands](t, observer.events, proto.EventPluginCommandsChanged)
		if changed {
			require.That(t, len(events) == 1 && events[0].Commands != nil && slices.Equal(events[0].Commands, info.PluginCommands) && maps.Equal(events[0].Bindings, info.PluginBindings), events)
		} else {
			require.That(t, len(events) == 0, events)
		}
		observer.events = nil
		return b
	}
	first := registry("a.show", false)
	run := func(name, id string) proto.PluginRunParams {
		return proto.PluginRunParams{Name: name, Binding: id, Blocks: true}
	}
	// A malformed host activation must never fall through to a slash command.
	for _, bad := range []any{"", nil, 3} {
		w.fails(proto.CodeBadRequest, proto.MethodPluginsRun, map[string]any{"name": first.Command, "binding": bad})
	}
	for _, bad := range []proto.PluginRunParams{
		run(first.Command, "forged"), run("a.other", first.ID), run("z.show", first.ID),
		{Name: first.Command, Binding: first.ID, Args: "forged"},
	} {
		w.fails(proto.CodeBackend, proto.MethodPluginsRun, bad)
	}
	count := func(name, want string) {
		t.Helper()
		got := callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, run(name+".count", ""))
		require.That(t, got.Notify == want, got)
	}
	count("a", "0")
	count("z", "0")
	result := callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, run(first.Command, first.ID))
	require.That(t, result.Open != nil && result.Open.Container == "inspector" && result.Open.Blocks[0].Text == "1" && result.Panel == nil, result)
	reload := proto.PluginReloadParams{ID: "a"}
	write("a", `m.bind("header.ctx_stat",{command="other"})`)
	w.fails(proto.CodeBackend, proto.MethodPluginsReload, reload)
	require.That(t, registry(first.Command, false) == first)
	count("a", "1")
	write("a", "")
	w.call(proto.MethodPluginsReload, reload, nil)
	second := registry(first.Command, true)
	require.That(t, second.ID != first.ID)
	w.fails(proto.CodeBackend, proto.MethodPluginsRun, run(first.Command, first.ID))
	count("a", "0")
	set := func(id string, enabled bool) {
		w.call(proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{ID: id, Enabled: enabled}, nil)
	}
	// A changed command list still carries the complete, unchanged binding.
	set("z", false)
	require.That(t, registry(first.Command, true) == second)
	set("z", true)
	require.That(t, registry(first.Command, true) == second)
	set("a", false)
	z := registry("z.show", true)
	set("a", true)
	registry("a.show", true)
	w.fails(proto.CodeBackend, proto.MethodPluginsRun, run(z.Command, z.ID))
	set("a", false)
	resumed := registry(z.Command, true)
	require.That(t, resumed.ID != z.ID)
	w.fails(proto.CodeBackend, proto.MethodPluginsRun, run(z.Command, z.ID))
	count("z", "0")
	set("z", false)
	registry("", true)
}
