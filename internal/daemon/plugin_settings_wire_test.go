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
)

func TestPluginSettingsOverWire(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	writeExamplePlugin(t, dir)
	source := filepath.Join(dir, "plugins", "example.lua")
	require.NoError(t, os.WriteFile(source, []byte("-- @name Review\n-- @description View status\n"+pluginExample), 0600))
	path := filepath.Join(dir, proto.DaemonConfigFile)
	const initial = `{"PLUGINS":["missing"],"trustedDirectories":["/work"],"backends":[],"listen":"127.0.0.1:8765"}`
	require.NoError(t, os.WriteFile(path, []byte(initial), 0600))
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = dir })
	a, b := f.connect(t), f.connect(t)
	info := callResult[proto.DaemonInfo](b, proto.MethodDaemonInfo, nil)
	require.That(t, slices.Contains(info.Features, proto.FeaturePluginSettings) && len(info.PluginCommands) == 0, info)
	list := callResult[proto.PluginList](a, proto.MethodPluginsList, nil)
	example := proto.PluginInfo{ID: "example", Name: "Review", Description: "View status", Available: true}
	missing := proto.PluginInfo{ID: "missing", Name: "missing", Enabled: true}
	require.That(t, slices.Equal(list.Plugins, []proto.PluginInfo{example, missing}), list)

	set := func(id string, on bool, want ...proto.PluginInfo) {
		t.Helper()
		v := proto.PluginSetEnabledParams{ID: id, Enabled: on}
		updated := callResult[proto.PluginList](a, proto.MethodPluginsSetEnabled, v)
		require.That(t, updated.Plugins != nil && slices.Equal(updated.Plugins, want), updated)
	}
	example.Enabled, example.Active = true, true
	set("example", true, example, missing)
	// A fan-out of list reads after invalidation should never get busy.
	ra, rb := a.send(proto.MethodPluginsList, nil), b.send(proto.MethodPluginsList, nil)
	for client, seq := range map[*wire]uint64{a: ra, b: rb} {
		var got proto.PluginList
		err := client.wait(seq, &got)
		require.That(t, err == nil && slices.Equal(got.Plugins, []proto.PluginInfo{example, missing}), got, err)
		require.That(t, hasEvent(client.events, proto.EventPluginsChanged) && hasEvent(client.events, proto.EventPluginCommandsChanged), client.events)
	}
	checkFile := func(ids ...string) {
		t.Helper()
		cfg, err := daemon.LoadConfig(dir)
		require.NoError(t, err)
		require.That(t, slices.Equal(cfg.Plugins, ids) && cfg.Plugins != nil && cfg.Backends != nil && slices.Equal(cfg.TrustedDirectories, []string{"/work"}), cfg)
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		st, err := os.Stat(path)
		require.NoError(t, err)
		require.That(t, st.Mode().Perm() == 0600 && strings.Contains(string(data), `"PLUGINS"`) && strings.Contains(string(data), `"listen": "127.0.0.1:8765"`), string(data))
	}
	checkFile("missing", "example")
	run := func(want string) {
		t.Helper()
		result := callResult[proto.PluginRunResult](b, proto.MethodPluginsRun, proto.PluginRunParams{Name: "example.review"})
		require.That(t, result.Notify == want, result)
	}
	run("ready")
	set("missing", false, example)
	run("called") // dropping an unavailable ID must not restart the other VM
	checkFile("example")

	// Both kinds of reload invalidate the catalog even if commands don't change.
	b.events = nil
	require.NoError(t, f.s.Reload())
	run("ready")
	require.That(t, hasEvent(b.events, proto.EventPluginsChanged), b.events)
	b.events = nil
	b.call(proto.MethodDaemonReload, nil, nil)
	require.That(t, hasEvent(b.events, proto.EventPluginsChanged), b.events)

	require.NoError(t, os.Remove(source))
	set("example", false)
	checkFile()
	info = callResult[proto.DaemonInfo](b, proto.MethodDaemonInfo, nil)
	require.That(t, len(info.PluginCommands) == 0, info)
	b.fails(proto.CodeBackend, proto.MethodPluginsRun, proto.PluginRunParams{Name: "example.review"})
}

func TestPluginSettingsRejectInvalidChanges(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	writeExamplePlugin(t, dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "bad.lua"), []byte(`error("SECRET")`), 0600))
	path := filepath.Join(dir, proto.DaemonConfigFile)
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = dir })
	w := f.connect(t)
	for _, raw := range []string{
		`{}`, `{"id":"example"}`, `{"id":"example","enabled":null}`, `{"id":"example","enabled":1}`,
		`{"id":"example","enabled":true,"enabled":false}`, `{"id":"../example","enabled":true}`,
		`{"id":"example","enabled":true,"source":"return {}"}`, `{"id":"example","enabled":true,"path":"x"}`,
	} {
		w.fails(proto.CodeBadRequest, proto.MethodPluginsSetEnabled, json.RawMessage(raw))
	}
	reject := func(id string, enabled bool) {
		t.Helper()
		err := w.wait(w.send(proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{ID: id, Enabled: enabled}), nil)
		require.That(t, err != nil && !strings.Contains(err.Message, "SECRET") && !strings.Contains(err.Message, dir), err)
	}
	reject("bad", true)
	reject("absent", true)
	_, err := os.Stat(path)
	require.That(t, os.IsNotExist(err) && !hasEvent(w.events, proto.EventPluginsChanged), err, w.events)
	w.call(proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{ID: "example", Enabled: true}, nil)
	cfg, err := daemon.LoadConfig(dir)
	require.That(t, err == nil && slices.Equal(cfg.Plugins, []string{"example"}), cfg, err)
	w.events = nil
	for _, invalid := range []string{`{"SECRET":true}`, `{"plugins":[],"PLUGINS":["example"]}`, `{"plugins":null}`} {
		require.NoError(t, os.WriteFile(path, []byte(invalid), 0600))
		reject("example", false)
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.That(t, string(got) == invalid, "invalid configuration overwritten")
	}
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, slices.Equal(info.PluginCommands, []string{"example.review"}) && !hasEvent(w.events, proto.EventPluginsChanged), info, w.events)
}
