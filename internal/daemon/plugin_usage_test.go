package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type pluginUsageDriver struct{ usageTestDriver }

func (pluginUsageDriver) Discover(context.Context, string) (driver.Page, error) {
	return driver.Page{}, nil
}

func TestPluginUsageSettings(t *testing.T) {
	dir := privateStateDir(t)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	for id, src := range map[string]string{
		"live": `return {id="live", setup=function(m)
			local n = 0
			m.usage.subscribe()
			m.command("show",function(c)
				n = n + 1
				local out = ""
				for _, p in ipairs(m.usage.plans()) do out = out .. ":" .. p.item end
				c:notify(n .. out)
			end)
		end}`,
		"other": "-- @usage\nerror('do not run')",
		"plain": "-- @name No usage",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", id+".lua"), []byte(src), 0600))
	}
	config := filepath.Join(dir, proto.DaemonConfigFile)
	const original = `{"plugins":["live"],"backends":[]}`
	require.NoError(t, os.WriteFile(config, []byte(original), 0600))
	var calls atomic.Int32
	var omitFable atomic.Bool
	instance := func(id string, providers ...string) driver.Instance {
		d := pluginUsageDriver{usageTestDriver{providers: providers, read: func(_ context.Context, p string) ([]driver.PlanQuota, error) {
			calls.Add(1)
			if p == "anthropic" {
				rows := []driver.PlanQuota{{Provider: p, Item: "claude", Label: "Claude"}}
				if !omitFable.Load() {
					rows = append(rows, driver.PlanQuota{Provider: p, Item: "model.fable", Label: " Fable\n"})
				}
				return rows, nil
			}
			value := 71.234
			return []driver.PlanQuota{{Provider: p, Item: "codex", Label: "Codex", RemainingPercent: &value, ResetAt: 123456789}}, nil
		}}}
		return driver.Instance{ID: id, Kind: id, Driver: d}
	}
	pi := instance("pi", "openai-codex", "anthropic")
	cx := instance("codex", "openai-codex")
	var s *Server
	var watcher *peer
	start := func(enabled []string, instances ...driver.Instance) {
		t.Helper()
		registry, err := driver.NewRegistry(instances...)
		require.NoError(t, err)
		s, err = New(Config{Token: "test", Backends: registry, StateDir: dir, Plugins: enabled})
		require.NoError(t, err)
		watcher = &peer{s: s, ctx: s.ctx, out: make(chan outgoing, 64)}
		s.mu.Lock()
		s.peers[watcher] = true
		s.mu.Unlock()
	}
	start(nil, pi, cx)
	defer func() { require.NoError(t, s.Close()) }()
	request := func(method string, params any, code string) proto.PluginList {
		t.Helper()
		p := &peer{s: s, ctx: s.ctx, out: make(chan outgoing, 1)}
		s.dispatch(p, proto.Frame{ID: 1, Method: method, Params: marshal(params)})
		var frame proto.Frame
		select {
		case msg := <-p.out:
			require.NoError(t, json.Unmarshal(msg.data, &frame))
		case <-time.After(3 * time.Second):
			t.Fatal("missing settings reply")
		}
		var list proto.PluginList
		if code != "" {
			require.That(t, frame.Error != nil && frame.Error.Code == code && !strings.Contains(frame.Error.Message, dir), frame)
		} else {
			require.That(t, frame.Error == nil && !strings.Contains(string(frame.Result), "71.234"), frame)
			require.NoError(t, json.Unmarshal(frame.Result, &list))
		}
		return list
	}
	list := func() proto.PluginList { return request(proto.MethodPluginsList, struct{}{}, "") }
	changes := func(want int) {
		t.Helper()
		timeout := time.After(3 * time.Second)
		for want > 0 || len(watcher.out) > 0 {
			select {
			case out := <-watcher.out:
				var f proto.Frame
				require.NoError(t, json.Unmarshal(out.data, &f))
				if f.Event == proto.EventPluginsChanged {
					require.That(t, want > 0 && string(f.Data) == "{}", f)
					want--
				}
			case <-timeout:
				t.Fatalf("missing %d plugin invalidations", want)
			}
		}
	}
	require.That(t, len(list().UsageSources) == 0 && calls.Load() == 0, "listing invented items or polled")
	require.NoError(t, s.Reload())
	changes(4) // reload and three distinct provider groups
	got := list()
	require.That(t, len(got.Plugins) == 3 && got.Plugins[0].Usage && got.Plugins[1].Usage && !got.Plugins[1].Active && !got.Plugins[2].Usage, got)
	var want []proto.PluginUsageSource
	for _, id := range []string{"live", "other"} {
		want = append(want,
			proto.PluginUsageSource{ID: id, InstanceID: "pi", Provider: "openai-codex", Item: "codex", Label: "pi-codex", Enabled: true},
			proto.PluginUsageSource{ID: id, InstanceID: "pi", Provider: "anthropic", Item: "claude", Label: "pi-claude", Enabled: true},
			proto.PluginUsageSource{ID: id, InstanceID: "pi", Provider: "anthropic", Item: "model.fable", Label: "pi-fable", Enabled: true},
			proto.PluginUsageSource{ID: id, InstanceID: "codex", Provider: "openai-codex", Item: "codex", Label: "codex-codex", Enabled: true})
	}
	require.That(t, slices.Equal(got.UsageSources, want), got)
	const method = proto.MethodPluginsSetUsageSource
	set := func(row proto.PluginUsageSource, enabled bool, code string) proto.PluginList {
		t.Helper()
		return request(method, proto.PluginSetUsageSourceParams{ID: row.ID, InstanceID: row.InstanceID, Provider: row.Provider, Item: row.Item, Enabled: enabled}, code)
	}
	for _, id := range []string{"plain", "missing", "../live"} {
		row := want[0]
		row.ID = id
		set(row, false, proto.CodeBadRequest)
	}
	stale := want[2]
	stale.InstanceID = "codex"
	set(stale, false, proto.CodeBadRequest)
	stale = want[2]
	stale.Item = "old.window"
	set(stale, false, proto.CodeBadRequest)
	changes(0)
	show := func(expected string) {
		t.Helper()
		res, err := s.plugins.manager.Run(t.Context(), "live.show", "")
		require.NoError(t, err)
		require.That(t, res.Notify == expected, res)
	}
	show("1:codex:claude:model.fable:codex")
	want[1].Enabled = false
	require.That(t, slices.Equal(set(want[1], false, "").UsageSources, want), "wrong row disabled")
	changes(1)
	show("2:codex:model.fable:codex") // same VM, shared request still needed
	set(want[1], false, "")
	changes(0)
	path := filepath.Join(dir, pluginUsageFile)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	st, err := os.Stat(path)
	require.NoError(t, err)
	require.That(t, runtime.GOOS == "windows" || st.Mode().Perm() == 0600, st.Mode())
	state, ok := readPluginUsage(path)
	require.That(t, ok && len(state.Disabled) == 1 && state.Disabled[0].Item == "claude" && len(state.Items) == 4 && !strings.Contains(string(data), "123456789"), string(data))
	require.NoError(t, os.Rename(path, path+".bak"))
	require.NoError(t, os.Mkdir(path, 0700))
	set(want[2], false, proto.CodeBackend)
	require.That(t, slices.Equal(list().UsageSources, want), "failed save changed settings")
	show("3:codex:model.fable:codex")
	changes(0)
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Rename(path+".bak", path))
	for _, i := range []int{0, 2, 3, 7} {
		want[i].Enabled = false
		require.That(t, slices.Equal(set(want[i], false, "").UsageSources, want), i)
	}
	changes(4)
	show("4")
	checkDemand := func(expected ...bool) {
		t.Helper()
		s.usage.mu.Lock()
		defer s.usage.mu.Unlock()
		for i, on := range expected {
			require.That(t, (s.usage.parts[i].active != nil) == on, i, on)
		}
	}
	checkDemand(false, false, false)
	require.NoError(t, s.Reload())
	checkDemand(false, false, false)
	require.NoError(t, s.Close())
	// A missing plugin and a removed instance cannot lose their preferences
	// when a different source is changed, or appear in the current directory.
	other := filepath.Join(dir, "plugins", "other.lua")
	require.NoError(t, os.Rename(other, other+".bak"))
	start([]string{"live"}, pi)
	checkDemand(false, false)
	require.That(t, slices.Equal(list().UsageSources, want[:3]), "stale sources listed")
	set(want[3], true, proto.CodeBadRequest)
	set(want[2], true, "")
	checkDemand(false, true)
	set(want[2], false, "")
	checkDemand(false, false)
	require.NoError(t, s.Close())
	require.NoError(t, os.Rename(other+".bak", other))
	before := calls.Load()
	start([]string{"live"}, pi, cx)
	checkDemand(false, false, false)
	require.That(t, slices.Equal(list().UsageSources, want) && calls.Load() == before, "restart lost preferences or polled")
	set(want[3], true, "")
	checkDemand(false, false, true)
	// A later successful report can retire a window. It must disappear from
	// both the response directory and the next startup's demand calculation.
	omitFable.Store(true)
	set(want[2], true, "")
	changes(3) // two enables and one directory change
	checkDemand(false, false, true)
	set(want[2], false, proto.CodeBadRequest)
	state, ok = readPluginUsage(path)
	require.That(t, ok && len(state.Items) == 3 && len(list().UsageSources) == 6, state)
	data, err = os.ReadFile(config)
	require.NoError(t, err)
	require.That(t, string(data) == original, string(data))
}

func TestPluginUsageChangeStrict(t *testing.T) {
	const prefix = `{"id":"live","instanceId":"pi","provider":"anthropic","item":"claude"`
	for _, suffix := range []string{
		`}`, `,"enabled":null}`, `,"enabled":0}`, `,"Enabled":true}`,
		`,"enabled":true,"source":"/tmp/key"}`, `,"enabled":true,"enabled":false}`,
		`,"enabled":false,"ID":"live"}`, `,"enabled":false} {}`,
	} {
		_, err := pluginUsageChange([]byte(prefix + suffix))
		require.That(t, err != nil && wireErr(err).Code == proto.CodeBadRequest && !strings.Contains(err.Error(), "/tmp"), suffix, err)
	}
}

func TestPluginUsageStateStrict(t *testing.T) {
	path := filepath.Join(t.TempDir(), pluginUsageFile)
	const item = `{"instanceId":"pi","provider":"anthropic","item":"claude","label":"Claude"}`
	const valid = `{"disabled":[],"items":[` + item + `]}`
	for _, data := range []string{
		`{"items":[]}`, `{"disabled":null,"items":[]}`, `{"disabled":[],"items":[],"items":[]}`,
		`{"disabled":[],"items":[` + item + `,` + item + `]}`,
		strings.Replace(valid, `"Claude"`, `"user@example.com"`, 1),
		strings.Replace(valid, `"label"`, `"credits":9,"label"`, 1),
		strings.Replace(valid, `"claude"`, `"bad/item"`, 1),
		valid + strings.Repeat(" ", pluginUsageLimit),
	} {
		require.NoError(t, os.WriteFile(path, []byte(data), 0600))
		_, ok := readPluginUsage(path)
		require.That(t, !ok, "accepted malformed or oversized state", len(data))
	}
	require.NoError(t, os.WriteFile(path, []byte(valid), 0600))
	_, ok := readPluginUsage(path)
	require.That(t, ok, "private state rejected")
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Chmod(path, 0644))
		_, ok = readPluginUsage(path)
		require.That(t, !ok, "public state accepted")
		require.NoError(t, os.Chmod(path, 0600))
		require.NoError(t, os.Symlink(path, path+".link"))
		_, ok = readPluginUsage(path + ".link")
		require.That(t, !ok, "symlink followed")
	}
}

func TestPluginUsageLabels(t *testing.T) {
	var rows []usageItem
	for _, label := range []string{"Codex 5h", "Codex 7d", "Codex (Spark)", "Codex 5H", "Codex 5h-2"} {
		rows = append(rows, usageItem{plugin.UsageSource{InstanceID: "work"}, label})
	}
	got := usageSourceLabels(rows)
	require.That(t, slices.Equal(got, []string{"work-codex-5h", "work-codex-7d", "work-codex-spark", "work-codex-5h-2", "work-codex-5h-2-2"}), got)
}

// A successful empty report replaces its group's saved catalog; a group
// that is no longer registered keeps its items and its disabled keys.
func TestPluginUsageSaveEmptyGroup(t *testing.T) {
	dir := privateStateDir(t)
	cl := plugin.UsageSource{InstanceID: "pi", Provider: "anthropic", Item: "claude"}
	gone := plugin.UsageSource{InstanceID: "old", Provider: "anthropic", Item: "claude"}
	s := &Server{ctx: t.Context(), usageGroups: []usageGroup{{instanceID: "pi", provider: "anthropic"}}}
	s.cfg.StateDir = dir
	off := []disabledUsage{{"live", cl}, {"live", gone}}
	require.That(t, s.savePluginUsage(off, []usageItem{{cl, "Claude"}, {gone, "Claude"}}))
	require.That(t, s.savePluginUsage(off, nil))
	state, ok := readPluginUsage(filepath.Join(dir, pluginUsageFile))
	require.That(t, ok && slices.Equal(state.Items, []usageItem{{gone, "Claude"}}) && slices.Equal(state.Disabled, off), state)
	s.usageGroups = append(s.usageGroups, usageGroup{instanceID: "old", provider: "anthropic"})
	require.That(t, s.savePluginUsage(off, nil))
	checkEmpty := func() {
		t.Helper()
		state, ok := readPluginUsage(filepath.Join(dir, pluginUsageFile))
		require.That(t, ok && state.Items != nil && len(state.Items) == 0 && slices.Equal(state.Disabled, off), state)
	}
	checkEmpty()
	// Neither an invalid replacement nor shutdown may clear the saved keys.
	require.That(t, !s.savePluginUsage([]disabledUsage{off[0], off[0]}, nil))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.ctx = ctx
	require.That(t, !s.savePluginUsage(nil, nil))
	checkEmpty()
}

func TestQuotaExampleUpgrade(t *testing.T) {
	t.Run("startup", func(t *testing.T) { checkQuotaUpgrade(t, false) })
	t.Run("reload", func(t *testing.T) { checkQuotaUpgrade(t, true) })
}

func checkQuotaUpgrade(t *testing.T, hot bool) {
	t.Helper()
	dir := privateStateDir(t)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	code, err := os.ReadFile("../../examples/plugins/quota.lua")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "quota.lua"), code, 0600))
	if hot {
		legacy := strings.Replace(string(code), `id = "quota"`, `id = "planUsage"`, 1)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "planUsage.lua"), []byte(legacy), 0600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mogud.json"), []byte(`{"plugins":["quota"],"backends":[]}`), 0600))
	source := plugin.UsageSource{InstanceID: "pi", Provider: "anthropic", Item: "claude"}
	other := disabledUsage{"unrelated", source}
	old := pluginUsageState{Disabled: []disabledUsage{{"planUsage", source}, other}, Items: []usageItem{{source, "Claude"}}}
	path := filepath.Join(dir, pluginUsageFile)
	before := marshal(old)
	require.NoError(t, os.WriteFile(path, before, 0600))
	var calls atomic.Int32
	fake := pluginUsageDriver{usageTestDriver{providers: []string{"anthropic"}, read: func(context.Context, string) ([]driver.PlanQuota, error) {
		calls.Add(1)
		return []driver.PlanQuota{{Provider: "anthropic", Item: "claude", Label: "Claude"}}, nil
	}}}
	start := func(ids ...string) *Server {
		t.Helper()
		reg, err := driver.NewRegistry(driver.Instance{ID: "pi", Kind: "pi", Driver: fake})
		require.NoError(t, err)
		s, err := New(Config{Token: "test", Backends: reg, StateDir: dir, Plugins: ids})
		require.NoError(t, err)
		return s
	}
	func() {
		var s *Server
		if hot {
			s = start("planUsage")
		} else {
			s = start("quota")
		}
		defer s.Close()
		if hot {
			// A direct reload from the old ID can stage quota against cached
			// values even if all upstream requests are currently suppressed.
			s.plugins.manager.SetPlans([]plugin.Plan{{
				InstanceID: "pi", Provider: "anthropic", Item: "claude", Label: "Claude",
				Known: true, WindowMinutes: 10080, RemainingPercent: 42,
			}})
			require.NoError(t, s.Reload())
			_, cards := s.plugins.manager.DashboardSnapshot()
			require.That(t, len(cards) == 0, "disabled cached quota leaked on reload")
		}
		s.reloadMu.Lock()
		defer s.reloadMu.Unlock()
		list, err := s.pluginSettings(proto.PluginSetEnabledParams{})
		require.NoError(t, err)
		require.That(t, slices.ContainsFunc(list.UsageSources, func(row proto.PluginUsageSource) bool {
			return row.ID == "quota" && !row.Enabled && row.Item == "claude"
		}), list)
		require.That(t, !s.plugins.manager.WantsUsage("pi", "anthropic", []string{"claude"}) && calls.Load() == 0)
		unchanged, err := os.ReadFile(path)
		require.That(t, err == nil && string(unchanged) == string(before), "read rewrote usage settings")
		change := proto.PluginSetUsageSourceParams{ID: "quota", InstanceID: "pi", Provider: "anthropic", Item: "claude", Enabled: true}
		require.NoError(t, s.setPluginUsageSource(&list, change))
		require.That(t, slices.ContainsFunc(list.UsageSources, func(row proto.PluginUsageSource) bool {
			return row.ID == "quota" && row.Enabled && row.Item == "claude"
		}), list)
	}()
	after, ok := readPluginUsage(path)
	require.That(t, ok && slices.Equal(after.Disabled, []disabledUsage{other}), after)
	s := start("quota")
	defer s.Close()
	require.That(t, s.plugins.manager.WantsUsage("pi", "anthropic", []string{"claude"}))
}

func TestQuotaFilterPrecedence(t *testing.T) {
	source := plugin.UsageSource{InstanceID: "pi", Provider: "anthropic", Item: "claude"}
	old := pluginUsageState{Disabled: []disabledUsage{{"planUsage", source}}}
	require.That(t, slices.Equal(old.filters([]string{"quota"})["quota"], []plugin.UsageSource{source}))
	require.That(t, slices.Equal(old.forEdit("other", nil), old.Disabled))
	// Simultaneous installations and explicit new settings take precedence.
	require.That(t, len(old.filters([]string{"planUsage", "quota"})["quota"]) == 0)
	newSource := source
	newSource.Item = "other"
	old.Disabled = append(old.Disabled, disabledUsage{"quota", newSource})
	require.That(t, slices.Equal(old.filters([]string{"quota"})["quota"], []plugin.UsageSource{newSource}))
}
