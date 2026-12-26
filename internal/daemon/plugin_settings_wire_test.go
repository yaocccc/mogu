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

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPluginSettingsOverWire(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	writeExamplePlugin(t, dir)
	source := filepath.Join(dir, "plugins", "example.lua")
	require.NoError(t, os.WriteFile(source, []byte(strings.Replace(pluginExample, `id="example"`, `id="example", name="Review"`, 1)), 0600))
	path := filepath.Join(dir, proto.DaemonConfigFile)
	const initial = `{"PLUGINS":["missing"],"trustedDirectories":["/work"],"backends":[],"listen":"127.0.0.1:8765"}`
	require.NoError(t, os.WriteFile(path, []byte(initial), 0600))
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = dir })
	a, b := f.connect(t), f.connect(t)
	info := callResult[proto.DaemonInfo](b, proto.MethodDaemonInfo, nil)
	require.That(t, len(info.PluginCommands) == 0, info)
	list := callResult[proto.PluginList](a, proto.MethodPluginsList, nil)
	example := proto.PluginInfo{ID: "example", Name: "Review", Description: "View status", Available: true}
	missing := proto.PluginInfo{ID: "missing", Name: "missing", Enabled: true}
	require.That(t, reflect.DeepEqual(list.Plugins, []proto.PluginInfo{example, missing}), list)

	set := func(id string, on bool, want ...proto.PluginInfo) {
		t.Helper()
		v := proto.PluginSetEnabledParams{ID: id, Enabled: on}
		updated := callResult[proto.PluginList](a, proto.MethodPluginsSetEnabled, v)
		require.That(t, updated.Plugins != nil && slices.EqualFunc(updated.Plugins, want, func(a, b proto.PluginInfo) bool { return reflect.DeepEqual(a, b) }), updated)
	}
	example.Enabled, example.Active = true, true
	set("example", true, example, missing)
	// A fan-out of list reads after invalidation should never get busy.
	ra, rb := a.send(proto.MethodPluginsList, nil), b.send(proto.MethodPluginsList, nil)
	for client, seq := range map[*wire]uint64{a: ra, b: rb} {
		var got proto.PluginList
		err := client.wait(seq, &got)
		require.That(t, err == nil && reflect.DeepEqual(got.Plugins, []proto.PluginInfo{example, missing}), got, err)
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

func TestPluginWidgetRegistryOverWire(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	writeExamplePlugin(t, dir)
	path := filepath.Join(dir, "plugins", "example.lua")
	const source = `return {id="example", description="Test", onLoad=function(m)
		m.dashboard.register("one",{title="First",render=function() return {{kind="text",text="private card body"}} end})
		m.dashboard.register("two",{title="Second",render=function() return {{kind="text",text="private card body"}} end})
		m.sidebar.register("one",{title="Sidebar",render=function() return {} end})
	end}`
	require.NoError(t, os.WriteFile(path, []byte(source), 0600))
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = dir })
	a, b := f.connect(t), f.connect(t)
	info := func() []proto.PluginWidget {
		return callResult[proto.DaemonInfo](b, proto.MethodDaemonInfo, nil).PluginWidgets
	}
	require.That(t, info() != nil && len(info()) == 0)
	check := func(want []proto.PluginWidget, changed bool) {
		t.Helper()
		got := info()
		require.That(t, got != nil && slices.Equal(got, want), got)
		var changes []proto.PluginsChanged
		for _, frame := range b.events {
			if frame.Event == proto.EventPluginsChanged {
				var update proto.PluginsChanged
				require.NoError(t, json.Unmarshal(frame.Data, &update))
				require.That(t, !strings.Contains(string(frame.Data), "private card body"))
				changes = append(changes, update)
			}
		}
		require.That(t, len(changes) == 1 && (changes[0].Widgets != nil) == changed, changes)
		require.That(t, !changed || slices.Equal(changes[0].Widgets, want), changes)
		require.That(t, len(dashboardEvents(b)) == 0)
		b.events = nil
	}
	want := []proto.PluginWidget{
		{Kind: "card", ID: "example.one", Title: "First"},
		{Kind: "card", ID: "example.two", Title: "Second"},
		{Kind: "sidebar", ID: "example.one", Title: "Sidebar"},
	}
	a.call(proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{ID: "example", Enabled: true}, nil)
	check(want, true)
	require.NoError(t, os.WriteFile(path, []byte(`error("failed")`), 0600))
	require.That(t, f.s.Reload() != nil)
	check(want, false) // the retained VM still owns the same registrations
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(source, "First", "Renamed", 1)), 0600))
	require.NoError(t, f.s.Reload())
	want[0].Title = "Renamed"
	check(want, true)
	a.call(proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{ID: "example"}, nil)
	check(nil, true)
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
	for _, invalid := range []string{`{"plugins":["SECRET/bad"]}`, `{"plugins":[],"PLUGINS":["example"]}`, `{"plugins":null}`} {
		require.NoError(t, os.WriteFile(path, []byte(invalid), 0600))
		reject("example", false)
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.That(t, string(got) == invalid, "invalid configuration overwritten")
	}
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, slices.Equal(info.PluginCommands, []string{"example.review"}) && !hasEvent(w.events, proto.EventPluginsChanged), info, w.events)
	// Unknown fields in mogud.json do not block plugin toggles and are preserved on write-back.
	require.NoError(t, os.WriteFile(path, []byte(`{"plugins":["example"],"defaultBackend":"codex"}`), 0600))
	w.call(proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{ID: "example", Enabled: false}, nil)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.That(t, strings.Contains(string(got), `"defaultBackend": "codex"`), string(got))
}

func TestReloadOnePluginOverWire(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	writeExamplePlugin(t, dir)
	const cfg = `{"plugins":["example"],"backends":[]}`
	config := filepath.Join(dir, proto.DaemonConfigFile)
	require.NoError(t, os.WriteFile(config, []byte(cfg), 0600))
	install := func(version, text string) {
		t.Helper()
		text = strings.Replace(text, `id="example"`, `id="example", version="`+version+`", name="Demo `+version+`"`, 1)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "example.lua"), []byte(text), 0600))
	}
	withView := strings.Replace(pluginExample, "local last", `m.tools.register{driver={"pi","codex"},tool="review",card={title="Review"}}
  local last`, 1)
	install("1.0", withView)
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir, c.Plugins = dir, []string{"example"} })
	a, b := f.connect(t), f.connect(t)
	for _, raw := range []string{`{}`, `{"id":"other"}`, `{"id":"../other"}`, `{"id":"example","id":"other"}`, `{"id":"example","source":"x"}`, `{"ID":"example"}`} {
		a.fails(proto.CodeBadRequest, proto.MethodPluginsReload, json.RawMessage(raw))
	}
	get := func() proto.PluginInfo {
		return callResult[proto.PluginList](b, proto.MethodPluginsList, nil).Plugins[0]
	}
	params := proto.PluginReloadParams{ID: "example"}
	install("2.0", `return {id="example", description="Test", onLoad=function() error("DO_NOT_SEND") end}`)
	require.That(t, get().SourceChanged)
	a.fails(proto.CodeBackend, proto.MethodPluginsReload, params)
	old := get()
	require.That(t, slices.Equal(old.ToolViews, []string{"pi:review", "codex:review"}), old)
	require.That(t, old.Active && old.Name == "Demo 1.0" && old.ActiveVersion == "1.0" && old.Version == "2.0" && old.LoadError == "setup", old)
	require.That(t, hasEvent(b.events, proto.EventPluginsChanged))
	require.That(t, callResult[proto.PluginRunResult](b, proto.MethodPluginsRun, proto.PluginRunParams{Name: "example.review"}).Notify == "ready")
	install("2.0", strings.Replace(pluginExample, "ready", "updated", 1))
	now := callResult[proto.PluginList](a, proto.MethodPluginsReload, params).Plugins[0]
	require.That(t, now.Active && now.Name == "Demo 2.0" && now.ActiveVersion == "2.0" && !now.SourceChanged && now.LoadError == "" && len(now.ToolViews) == 0 && reflect.DeepEqual(get(), now), now)
	require.That(t, callResult[proto.PluginRunResult](b, proto.MethodPluginsRun, proto.PluginRunParams{Name: "example.review"}).Notify == "updated")
	data, err := os.ReadFile(config)
	require.NoError(t, err)
	require.That(t, string(data) == cfg)
	for _, frame := range append(a.events, b.events...) {
		require.That(t, !strings.Contains(string(frame.Data), "DO_NOT_SEND"))
	}
}
