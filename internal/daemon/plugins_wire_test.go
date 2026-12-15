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

const pluginExample = `return {id="example", setup=function(m)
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
  m.dashboard.register("status", {title="Status", render=function() return last end})
  m.sidebar.register("status", {title="Last event", render=function() return last end})
end}`

func TestPluginEventsAndDashboardWithoutBodies(t *testing.T) {
	fs := newFakeScan()
	fs.gate = make(chan struct{}) // plugin updates must not wait for a scan
	t.Cleanup(daemon.SetDashboard(fs.scan, nil, time.Hour))
	e := edgeBackendFixture(t, false, func(cfg *daemon.Config) {
		cfg.Plugins = []string{"missing", "example"} // isolate startup failures
		dir := filepath.Join(cfg.StateDir, "plugins")
		require.NoError(t, os.MkdirAll(dir, 0700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "example.lua"), []byte(pluginExample), 0600))
	})
	w := e.connect(t)
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, slices.Contains(info.Features, proto.FeaturePlugins) && slices.Equal(info.PluginCommands, []string{"example.review"}), info)
	first := subscribeDashboard(w)
	require.That(t, reflect.DeepEqual(first.PluginCards, []view.PluginCard{{ID: "example.status", Title: "Status", Text: "ready"}}), first)
	fs.waitStart(t)
	sidebar := sidebarChanges(e.w)
	m := openEdgePi(e)
	e.submit(m.Session, e.pi, "op", "private input", m.SelectionVersion, "accepted")
	want := "turn.completed:pi:" + m.LogicalID
	d, skip := nextDashboard(w, 0, func(d view.Dashboard) bool {
		return len(d.PluginCards) == 1 && d.PluginCards[0].Text == want
	})
	require.That(t, d.Revision > first.Revision && d.Loading, d)
	items := sidebar()
	require.That(t, reflect.DeepEqual(items, []view.PluginCard{{ID: "example.status", Title: "Last event", Text: want}}), items)
	r := callResult[proto.PluginRunResult](e.w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "example.review", Args: "x"})
	require.That(t, r.Notify == want && r.Editor == "draft x", r)
	next, _ := nextDashboard(w, skip, func(d view.Dashboard) bool {
		return len(d.PluginCards) == 1 && d.PluginCards[0].Text == "called"
	})
	require.That(t, next.Revision > d.Revision && fs.count() == 1, next)
	e.w.call(proto.MethodDaemonInfo, nil, nil)
	require.That(t, len(dashboardEvents(e.w)) == 0, "card sent to a non-subscriber")
}

func TestPluginConfigReloadAndUnload(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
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
	require.That(t, len(subscribeDashboard(w).PluginCards) == 0, "implicitly enabled plugin")
	enabled := []byte(`{"plugins":["example"]}`)
	require.NoError(t, os.WriteFile(config, enabled, 0600))
	require.NoError(t, f.s.Reload())
	params := proto.PluginRunParams{Name: "example.review"}
	for _, invalid := range []bool{true, false} {
		if invalid {
			require.NoError(t, os.WriteFile(config, []byte(`{"private":true}`), 0600))
		} else {
			require.NoError(t, os.WriteFile(config, enabled, 0600))
			require.NoError(t, os.WriteFile(path, []byte(`error("private")`), 0600))
		}
		err := f.s.Reload()
		require.That(t, err != nil && !strings.Contains(err.Error(), "private"), err)
		w.call(proto.MethodPluginsRun, params, nil) // previous VM still usable
	}
	require.NoError(t, os.WriteFile(config, []byte(`{"plugins":[]}`), 0600))
	require.NoError(t, f.s.Reload())
	w.fails(proto.CodeBackend, proto.MethodPluginsRun, params)
	require.That(t, len(subscribeDashboard(w).PluginCards) == 0, "stale plugin card")
	var lists [][]string
	for _, ev := range w.events {
		if ev.Event == proto.EventPluginCommandsChanged {
			var v proto.PluginCommands
			require.NoError(t, json.Unmarshal(ev.Data, &v))
			require.That(t, v.Commands != nil, "null command list")
			lists = append(lists, v.Commands)
		}
	}
	require.That(t, len(lists) == 2 && slices.Equal(lists[0], []string{params.Name}) && len(lists[1]) == 0, lists)
}

func writeExamplePlugin(t *testing.T, state string) {
	t.Helper()
	dir := filepath.Join(state, "plugins")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "example.lua"), []byte(pluginExample), 0600))
}

func TestPassiveDashboardSkipsScansButFollowsCards(t *testing.T) {
	fs := newFakeScan()
	t.Cleanup(daemon.SetDashboard(fs.scan, nil, time.Hour))
	f := setupWith(t, "", func(c *daemon.Config) {
		c.StateDir = filepath.Join(c.Cwd, "state")
		c.Plugins = []string{"example"}
		writeExamplePlugin(t, c.StateDir)
	})
	w := f.connect(t)
	passive := proto.DashboardSubscribeParams{Passive: true}
	first := callResult[view.Dashboard](w, proto.MethodDashboardSubscribe, passive)
	require.That(t, len(first.PluginCards) == 1 && first.PluginCards[0].Text == "ready", first)
	w.call(proto.MethodPluginsRun, proto.PluginRunParams{Name: "example.review"}, nil)
	nextDashboard(w, 0, func(d view.Dashboard) bool {
		return len(d.PluginCards) == 1 && d.PluginCards[0].Text == "called"
	})
	time.Sleep(50 * time.Millisecond)
	require.That(t, fs.count() == 0, "passive subscription started a scan")
	// Switching the same connection to a full subscription starts history.
	w.call(proto.MethodDashboardSubscribe, nil, nil)
	fs.waitStart(t)
	nextDashboard(w, 0, func(d view.Dashboard) bool { return turns(d) == 1 })
	// Back to passive: the subscription stays and nothing wants a scan.
	w.call(proto.MethodDashboardSubscribe, passive, nil)
	require.That(t, fs.count() == 1, fs.count())
}

func TestPassiveDashboardWithoutHistorySources(t *testing.T) {
	f := setupWith(t, "", func(c *daemon.Config) {
		c.StateDir = filepath.Join(c.Cwd, "state")
		c.BackendConfigs = []daemon.BackendConfig{}
		c.Plugins = []string{"example"}
		writeExamplePlugin(t, c.StateDir)
	})
	w := f.connect(t)
	for _, params := range []any{nil, struct{}{}, proto.DashboardSubscribeParams{}} {
		w.fails(proto.CodeUnavailable, proto.MethodDashboardSubscribe, params)
	}
	d := callResult[view.Dashboard](w, proto.MethodDashboardSubscribe, proto.DashboardSubscribeParams{Passive: true})
	require.That(t, d.Failed && !d.Loading && d.Window == nil && len(d.PluginCards) == 1, d)
	w.call(proto.MethodPluginsRun, proto.PluginRunParams{Name: "example.review"}, nil)
	next, _ := nextDashboard(w, 0, func(d view.Dashboard) bool {
		return len(d.PluginCards) == 1 && d.PluginCards[0].Text == "called"
	})
	require.That(t, next.Failed && !next.Loading, next)
}

// Each reader follows its own connection, including events received while
// waiting for a command reply. Empty replacements must be [], not null.
func sidebarChanges(w *wire) func() []view.PluginCard {
	n := len(w.events)
	return func() []view.PluginCard {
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
				return update.Items
			}
		}
	}
}

func TestPluginSidebarOverWire(t *testing.T) {
	const source = `return {id="notes", setup=function(m)
  local text = "ready"
  m.command("set", function(ctx) text = ctx.args end)
  m.sidebar.register("note", {title="Note", render=function() return text end})
end}`
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	path := filepath.Join(dir, "plugins", "notes.lua")
	require.NoError(t, os.Mkdir(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, []byte(source), 0600))
	config := filepath.Join(dir, proto.DaemonConfigFile)
	require.NoError(t, os.WriteFile(config, []byte(`{"plugins":["notes"]}`), 0600))
	f := setupWith(t, "", func(c *daemon.Config) {
		c.StateDir = dir
		c.BackendConfigs = []daemon.BackendConfig{}
		c.Plugins = []string{"notes"}
	})
	check := func(items []view.PluginCard, text string) {
		t.Helper()
		require.That(t, reflect.DeepEqual(items, []view.PluginCard{{ID: "notes.note", Title: "Note", Text: text}}), items)
	}
	info := func(w *wire) []view.PluginCard {
		return callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).PluginSidebar
	}
	// Neither connection subscribes to the Dashboard; no history sources exist.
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
	passive := proto.DashboardSubscribeParams{Passive: true}
	d := callResult[view.Dashboard](b, proto.MethodDashboardSubscribe, passive)
	require.That(t, len(d.PluginCards) == 0, d)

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
	require.That(t, len(dashboardEvents(b)) == 0, "sidebar changed the Dashboard")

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

func TestPluginPlanOverWire(t *testing.T) {
	const id = "place"
	src := []byte(`local placement = "floating"
return {id="place", setup=function(m)
  m.plan.place(function() return placement end)
  m.command("set", function(ctx) placement = ctx.args end)
end}`)
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	path := filepath.Join(dir, "plugins", id+".lua")
	require.NoError(t, os.Mkdir(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, src, 0600))
	config := filepath.Join(dir, proto.DaemonConfigFile)
	require.NoError(t, os.WriteFile(config, []byte(`{"plugins":["place"]}`), 0600))
	f := setupWith(t, "", func(c *daemon.Config) {
		c.StateDir = dir
		c.BackendConfigs = []daemon.BackendConfig{}
		c.Plugins = []string{id}
	})
	info := func(w *wire) string {
		return callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).PlanPlacement
	}
	// No session or Dashboard subscription. Check the entire payload,
	// including the explicit empty placement on unload.
	a, b := f.connect(t), f.connect(t)
	require.That(t, info(a) == "floating" && info(b) == "floating", "missing initial placement")
	seen := map[*wire]int{}
	expect := func(w *wire, want string) {
		t.Helper()
		for {
			if seen[w] == len(w.events) {
				w.read()
				continue
			}
			ev := w.events[seen[w]]
			seen[w]++
			require.That(t, ev.Event != proto.EventPluginSidebarChanged, "unexpected sidebar change")
			if ev.Event == proto.EventPluginPlanChanged {
				require.That(t, string(ev.Data) == `{"placement":"`+want+`"}`, string(ev.Data))
				require.That(t, info(w) == want, "stale daemon.info")
				return
			}
		}
	}
	set := func(value string) {
		a.call(proto.MethodPluginsRun, proto.PluginRunParams{Name: "place.set", Args: value}, nil)
	}
	set("sidebar")
	expect(a, "sidebar")
	expect(b, "sidebar")
	set("sidebar") // No duplicate update.
	set("floating")
	c := f.connect(t)
	if info(c) != "floating" {
		seen[c] = len(c.events) // only events after the handshake count
		expect(c, "floating")
	}
	expect(b, "floating")
	require.NoError(t, os.WriteFile(config, []byte(`{}`), 0600))
	require.NoError(t, f.s.Reload())
	expect(b, "")
}

// Command local names may be Unicode; the wire still uses pluginID.command.
func TestPluginUnicodeCommandOverWire(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	path := filepath.Join(dir, "plugins", "todo.lua")
	require.NoError(t, os.Mkdir(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, []byte(`return {id="todo", setup=function(m)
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
