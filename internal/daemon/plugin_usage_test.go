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
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

type pluginUsageDriver struct{ usageTestDriver }

func (pluginUsageDriver) Discover(context.Context, string) (driver.Page, error) {
	return driver.Page{}, nil
}

func TestPluginUsageSettings(t *testing.T) {
	dir := privateStateDir(t)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	for id, src := range map[string]string{
		"live": `return {id="live", description="Test", onLoad=function(m)
			local n = 0
			m.command("show",function(c) n = n + 1; c:notify(tostring(n)) end)
		end}`,
		"other": "-- @usage\nerror('do not run')",
		"plain": `return {id="plain", name="No usage", description="Test"}`,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", id+".lua"), []byte(src), 0600))
	}
	config := filepath.Join(dir, proto.DaemonConfigFile)
	const original = `{"plugins":["live","quota"],"backends":[]}`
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
	request := func(method string, params any, code string) proto.UsageSettings {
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
		var list proto.UsageSettings
		if code != "" {
			require.That(t, frame.Error != nil && frame.Error.Code == code && !strings.Contains(frame.Error.Message, dir), frame)
		} else {
			require.That(t, frame.Error == nil && !strings.Contains(string(frame.Result), "71.234"), frame)
			require.NoError(t, json.Unmarshal(frame.Result, &list))
		}
		return list
	}
	list := func() proto.UsageSettings { return request(proto.MethodUsageSettings, struct{}{}, "") }
	changes := func(want int) {
		t.Helper()
		timeout := time.After(3 * time.Second)
		for want > 0 || len(watcher.out) > 0 {
			select {
			case out := <-watcher.out:
				var f proto.Frame
				require.NoError(t, json.Unmarshal(out.data, &f))
				if f.Event == proto.EventUsageSettingsChanged {
					require.That(t, want > 0 && string(f.Data) == "{}", f)
					want--
				}
			case <-timeout:
				t.Fatalf("missing %d usage invalidations", want)
			}
		}
	}
	require.That(t, len(list().Sources) == 0 && calls.Load() == 0, "listing invented items or polled")
	require.NoError(t, os.WriteFile(config, []byte(original), 0600))
	require.NoError(t, s.Reload())
	changes(4) // switch and three distinct provider groups
	got := list()
	plugins, err := s.pluginSettings(proto.PluginSetEnabledParams{})
	require.NoError(t, err)
	require.That(t, len(plugins.Plugins) == 3 && len(plugins.UsageSources) == 0 && !plugins.Plugins[1].Usage && !plugins.Plugins[1].Active, plugins)
	want := []proto.UsageSource{
		{InstanceID: "pi", Provider: "openai-codex", Item: "codex", Label: "pi-codex", Enabled: true},
		{InstanceID: "pi", Provider: "anthropic", Item: "claude", Label: "pi-claude", Enabled: true},
		{InstanceID: "pi", Provider: "anthropic", Item: "model.fable", Label: "pi-fable", Enabled: true},
		{InstanceID: "codex", Provider: "openai-codex", Item: "codex", Label: "codex-codex", Enabled: true},
	}
	require.That(t, slices.Equal(got.Sources, want), got)
	set := func(row proto.UsageSource, enabled bool, code string) proto.UsageSettings {
		t.Helper()
		return request(proto.MethodUsageSetSource, proto.UsageSetSourceParams{InstanceID: row.InstanceID, Provider: row.Provider, Item: row.Item, Enabled: enabled}, code)
	}
	for _, id := range []string{"plain", "other", "live", "missing", "../live"} {
		request(proto.MethodPluginsSetUsageSource, proto.PluginSetUsageSourceParams{ID: id, InstanceID: "pi", Provider: "anthropic", Item: "claude"}, proto.CodeBadRequest)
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
	show("1")
	want[1].Enabled = false
	require.That(t, slices.Equal(set(want[1], false, "").Sources, want), "wrong row disabled")
	changes(1)
	show("2") // same VM, shared request still needed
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
	require.That(t, slices.Equal(list().Sources, want), "failed save changed settings")
	show("3")
	changes(0)
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Rename(path+".bak", path))
	for _, i := range []int{0, 2, 3} {
		want[i].Enabled = false
		require.That(t, slices.Equal(set(want[i], false, "").Sources, want), i)
	}
	changes(3)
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
	require.That(t, slices.Equal(list().Sources, want[:3]), "stale sources listed")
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
	require.That(t, slices.Equal(list().Sources, want) && calls.Load() == before, "restart lost preferences or polled")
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
	require.That(t, ok && len(state.Items) == 3 && len(list().Sources) == 3, state)
	data, err = os.ReadFile(config)
	require.NoError(t, err)
	require.That(t, string(data) == original, string(data))
}

func TestPluginUsageChangeStrict(t *testing.T) {
	const prefix = `{"id":"quota","instanceId":"pi","provider":"anthropic","item":"claude"`
	for _, suffix := range []string{
		`}`, `,"enabled":null}`, `,"enabled":0}`, `,"Enabled":true}`,
		`,"enabled":true,"source":"/tmp/key"}`, `,"enabled":true,"enabled":false}`,
		`,"enabled":false,"ID":"live"}`, `,"enabled":false} {}`,
	} {
		_, err := usageChange(proto.MethodPluginsSetUsageSource, []byte(prefix+suffix))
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
		rows = append(rows, usageItem{usageSource{InstanceID: "work"}, label})
	}
	got := usageSourceLabels(rows)
	require.That(t, slices.Equal(got, []string{"work-codex-5h", "work-codex-7d", "work-codex-spark", "work-codex-5h-2", "work-codex-5h-2-2"}), got)
}

// A successful empty report replaces its group's saved catalog; a group
// that is no longer registered keeps its items and its disabled keys.
func TestPluginUsageSaveEmptyGroup(t *testing.T) {
	dir := privateStateDir(t)
	cl := usageSource{InstanceID: "pi", Provider: "anthropic", Item: "claude"}
	gone := usageSource{InstanceID: "old", Provider: "anthropic", Item: "claude"}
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

func TestQuotaFiltersAtStartupAndReload(t *testing.T) {
	t.Run("startup", func(t *testing.T) { checkQuotaFilters(t, false) })
	t.Run("reload", func(t *testing.T) { checkQuotaFilters(t, true) })
}

func checkQuotaFilters(t *testing.T, hot bool) {
	t.Helper()
	dir := privateStateDir(t)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	for _, id := range []string{"quota", "planUsage"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", id+".lua"), []byte(`error("must not run")`), 0600))
	}
	config := filepath.Join(dir, proto.DaemonConfigFile)
	const legacy = `{"plugins":["quota"],"backends":[]}`
	require.NoError(t, os.WriteFile(config, []byte(legacy), 0600))
	source := usageSource{InstanceID: "pi", Provider: "anthropic", Item: "claude"}
	other := disabledUsage{"unrelated", source}
	state := pluginUsageState{Disabled: []disabledUsage{{"quota", source}, other}, Items: []usageItem{{source, "Claude"}}}
	path := filepath.Join(dir, pluginUsageFile)
	before := marshal(state)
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
			require.NoError(t, os.WriteFile(config, []byte(`{"plugins":["planUsage"],"planUsage":false}`), 0600))
			s = start("planUsage")
			require.That(t, !s.usageSettings().Enabled)
			require.NoError(t, os.WriteFile(config, []byte(legacy), 0600))
		} else {
			s = start("quota")
		}
		defer s.Close()
		if hot {
			// Even a direct subscriber's cached rows stay filtered on reload.
			s.usage.mu.Lock()
			s.usage.snapshot = []view.PlanQuota{{
				InstanceID: "pi", Provider: "anthropic", Item: "claude", Label: "Claude",
				WindowMinutes: 10080, RemainingPercent: new(42.0),
			}}
			s.usage.mu.Unlock()
			require.NoError(t, s.Reload())
			_, cards := s.dashboardCards()
			require.That(t, len(cards) == 0, "disabled cached quota leaked on reload")
		}
		s.reloadMu.Lock()
		defer s.reloadMu.Unlock()
		list, err := s.pluginSettings(proto.PluginSetEnabledParams{})
		require.NoError(t, err)
		require.That(t, len(list.Plugins) == 0 && len(s.plugins.manager.IDs()) == 0, list)
		settings := s.usageSettings()
		require.That(t, settings.Enabled && settings.Available && len(settings.Sources) == 1 && !settings.Sources[0].Enabled && settings.Sources[0].Item == "claude", settings)
		require.That(t, calls.Load() == 0)
		unchanged, err := os.ReadFile(path)
		require.That(t, err == nil && string(unchanged) == string(before), "read rewrote usage settings")
		change := proto.UsageSetSourceParams{InstanceID: "pi", Provider: "anthropic", Item: "claude", Enabled: true}
		require.NoError(t, s.setUsageSource(change))
		require.That(t, s.usageSettings().Sources[0].Enabled)
	}()
	after, ok := readPluginUsage(path)
	require.That(t, ok && slices.Equal(after.Disabled, []disabledUsage{other}), after)
	s := start("quota")
	defer s.Close()
	s.usage.mu.Lock()
	defer s.usage.mu.Unlock()
	require.That(t, s.wantsUsageLocked(0))
}

func TestQuotaFiltersSurviveEdits(t *testing.T) {
	for _, edit := range []string{"source", "switch", "plugin"} {
		t.Run(edit, func(t *testing.T) {
			dir := privateStateDir(t)
			config, path := filepath.Join(dir, proto.DaemonConfigFile), filepath.Join(dir, pluginUsageFile)
			const original = `{"planUsage":true,"backends":[]}`
			current := usageSource{"pi", "anthropic", "claude"}
			gone := usageSource{"old", "anthropic", "claude"}
			// Other IDs are opaque, even when they refer to the same source.
			keep := []disabledUsage{{"quota", gone}, {"planUsage", current}, {"unrelated", current}}
			before := marshal(pluginUsageState{
				Disabled: append(keep, disabledUsage{"quota", current}),
				Items:    []usageItem{{current, "Claude"}},
			})
			require.NoError(t, os.WriteFile(path, before, 0600))
			require.NoError(t, os.WriteFile(config, []byte(original), 0600))
			var calls atomic.Int32
			fake := pluginUsageDriver{usageTestDriver{providers: []string{"anthropic"}, read: func(context.Context, string) ([]driver.PlanQuota, error) {
				calls.Add(1)
				return []driver.PlanQuota{{Provider: "anthropic", Item: "claude", Label: "Claude"}}, nil
			}}}
			start := func() *Server {
				t.Helper()
				reg, err := driver.NewRegistry(driver.Instance{ID: "pi", Kind: "pi", Driver: fake})
				require.NoError(t, err)
				s, err := New(Config{Token: "test", Backends: reg, StateDir: dir})
				require.NoError(t, err)
				return s
			}
			check := func(s *Server, enabled bool) {
				t.Helper()
				got := s.usageSettings()
				require.That(t, got.Available && got.Enabled && len(got.Sources) == 1 && got.Sources[0].Enabled == enabled, got)
				s.usage.mu.Lock()
				defer s.usage.mu.Unlock()
				require.That(t, (s.usage.parts[0].active != nil) == enabled && (enabled || calls.Load() == 0), calls.Load())
			}
			func() {
				if edit == "switch" {
					require.NoError(t, os.WriteFile(config, []byte(`{"planUsage":false}`), 0600))
				}
				s := start()
				defer s.Close()
				if edit == "switch" {
					require.That(t, !s.usageSettings().Sources[0].Enabled, "switch reset quota filter")
					require.NoError(t, os.WriteFile(config, []byte(original), 0600))
					require.NoError(t, s.Reload())
				}
				s.reloadMu.Lock()
				defer s.reloadMu.Unlock()
				check(s, false)
				configFile, err := os.Stat(config)
				require.NoError(t, err)
				usageFile, err := os.Stat(path)
				require.NoError(t, err)
				change := proto.UsageSetSourceParams{InstanceID: "pi", Provider: "anthropic", Item: "claude"}
				require.NoError(t, s.setUsageSource(change))
				require.NoError(t, s.setQuotaEnabled(true))
				for name, want := range map[string]string{config: original, path: string(before)} {
					data, err := os.ReadFile(name)
					require.That(t, err == nil && string(data) == want, "read or no-op rewrote", name)
				}
				for name, file := range map[string]os.FileInfo{config: configFile, path: usageFile} {
					now, err := os.Stat(name)
					require.That(t, err == nil && os.SameFile(file, now), "no-op replaced", name)
				}
				switch edit {
				case "source":
					change.Enabled = true
					require.NoError(t, s.setUsageSource(change))
				case "switch":
					require.NoError(t, s.setQuotaEnabled(false))
				case "plugin":
					require.NoError(t, os.WriteFile(config, []byte(`{"plugins":["planUsage","missing"],"backends":[]}`), 0600))
					_, err := s.setPluginEnabled(proto.PluginSetEnabledParams{ID: "missing"})
					require.NoError(t, err)
				}
				now, err := os.Stat(path)
				require.That(t, err == nil && os.SameFile(usageFile, now) == (edit != "source"), "only a source edit should replace filters")
			}()
			state, ok := readPluginUsage(path)
			require.That(t, ok && state.filters()[gone], state)
			if edit == "source" {
				require.That(t, slices.Equal(state.Disabled, keep), state)
			} else {
				data, err := os.ReadFile(path)
				require.That(t, err == nil && string(data) == string(before), "config edit rewrote filters")
			}
			cfg, err := LoadConfig(dir)
			require.That(t, err == nil && cfg.Backends != nil && cfg.legacyPlugins == nil && cfg.quotaEnabled() == (edit != "switch"), cfg)
			s := start()
			defer s.Close()
			s.reloadMu.Lock()
			defer s.reloadMu.Unlock()
			if edit == "switch" {
				require.NoError(t, s.setQuotaEnabled(true))
			}
			check(s, edit == "source")
		})
	}
}

func TestQuotaRejectsStaleEdits(t *testing.T) {
	for _, edit := range []string{"source", "switch"} {
		t.Run(edit, func(t *testing.T) {
			dir := privateStateDir(t)
			config, path := filepath.Join(dir, proto.DaemonConfigFile), filepath.Join(dir, pluginUsageFile)
			a := usageSource{"pi", "openai-codex", "codex"}
			b := usageSource{"pi", "anthropic", "claude"}
			state := pluginUsageState{
				Disabled: []disabledUsage{{"quota", a}, {"quota", b}},
				Items:    []usageItem{{a, "Codex"}, {b, "Claude"}},
			}
			before := marshal(state)
			require.NoError(t, os.WriteFile(path, before, 0600))
			require.NoError(t, os.WriteFile(config, []byte(`{"planUsage":false}`), 0600))
			start := func() *Server {
				t.Helper()
				fake := pluginUsageDriver{usageTestDriver{providers: []string{a.Provider, b.Provider}, read: func(_ context.Context, provider string) ([]driver.PlanQuota, error) {
					if provider == b.Provider {
						t.Error("polled disabled group B")
					}
					return []driver.PlanQuota{{Provider: a.Provider, Item: a.Item, Label: "Codex"}}, nil
				}}}
				reg, err := driver.NewRegistry(driver.Instance{ID: "pi", Kind: "pi", Driver: fake})
				require.NoError(t, err)
				s, err := New(Config{Token: "test", Backends: reg, StateDir: dir})
				require.NoError(t, err)
				return s
			}
			check := func(s *Server, enabledA bool) {
				t.Helper()
				got := s.usageSettings()
				require.That(t, got.Available && got.Enabled && len(got.Sources) == 2 && got.Sources[0].Enabled == enabledA && !got.Sources[1].Enabled, got)
				s.usage.mu.Lock()
				defer s.usage.mu.Unlock()
				require.That(t, (s.usage.parts[0].active != nil) == enabledA && s.usage.parts[1].active == nil)
			}
			func() {
				s := start()
				defer s.Close()
				const updated = `{"planUsage":true}`
				require.NoError(t, os.WriteFile(config, []byte(updated), 0600))
				state.Disabled = state.Disabled[:1]
				external := marshal(state)
				require.NoError(t, os.WriteFile(path, external, 0600))
				change := proto.UsageSetSourceParams{InstanceID: a.InstanceID, Provider: a.Provider, Item: a.Item, Enabled: true}
				s.reloadMu.Lock()
				var err error
				if edit == "source" {
					err = s.setUsageSource(change)
				} else {
					err = s.setQuotaEnabled(true)
				}
				got := s.usageSettings()
				s.reloadMu.Unlock()
				require.That(t, err != nil, "accepted edit with stale filters")
				require.That(t, !got.Available && !got.Enabled && !got.Sources[0].Enabled && !got.Sources[1].Enabled, got)
				for name, want := range map[string]string{config: updated, path: string(external)} {
					data, err := os.ReadFile(name)
					require.That(t, err == nil && string(data) == want, "rejected edit rewrote", name)
				}
				require.NoError(t, os.WriteFile(path, before, 0600))
				require.NoError(t, s.Reload())
				s.reloadMu.Lock()
				defer s.reloadMu.Unlock()
				check(s, false)
				// Our own edits must not require another reload.
				require.NoError(t, s.setQuotaEnabled(false))
				require.NoError(t, s.setUsageSource(change))
				require.NoError(t, s.setQuotaEnabled(true))
				check(s, true)
			}()
			s := start()
			defer s.Close()
			s.reloadMu.Lock()
			defer s.reloadMu.Unlock()
			check(s, true)
		})
	}
}

func TestPluginSettingsReadOnlyQuota(t *testing.T) {
	for _, mode := range []string{"flag", "explicit", "external", "directory"} {
		t.Run(mode, func(t *testing.T) {
			dir := privateStateDir(t)
			require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "live.lua"), []byte(`return {id="live", description="Test", onLoad=function() end}`), 0600))
			config, path := filepath.Join(dir, proto.DaemonConfigFile), filepath.Join(dir, pluginUsageFile)
			original := `{"plugins":["planUsage"],"backends":[]}`
			current := usageSource{"pi", "anthropic", "claude"}
			state := pluginUsageState{Disabled: []disabledUsage{{"quota", current}}, Items: []usageItem{{current, "Claude"}}}
			if mode == "explicit" {
				original = `{"planUsage":false,"backends":[]}`
			} else {
				state.Disabled = append(state.Disabled, disabledUsage{"quota", usageSource{"old", "anthropic", "claude"}})
			}
			require.NoError(t, os.WriteFile(config, []byte(original), 0600))
			require.NoError(t, os.WriteFile(path, marshal(state), 0600))
			start := func(noPlan bool) *Server {
				t.Helper()
				fake := pluginUsageDriver{usageTestDriver{providers: []string{"anthropic"}, read: func(context.Context, string) ([]driver.PlanQuota, error) {
					t.Error("polled disabled source")
					return nil, nil
				}}}
				reg, err := driver.NewRegistry(driver.Instance{ID: "pi", Kind: "pi", Driver: fake})
				require.NoError(t, err)
				s, err := New(Config{Token: "test", Backends: reg, StateDir: dir, NoPlanUsage: noPlan})
				require.NoError(t, err)
				return s
			}
			func() {
				s := start(mode == "flag" || mode == "explicit")
				defer s.Close()
				s.reloadMu.Lock()
				defer s.reloadMu.Unlock()
				switch mode {
				case "external":
					state.Disabled = append(state.Disabled, disabledUsage{"other", current})
					require.NoError(t, os.WriteFile(path, marshal(state), 0600))
				case "directory":
					require.NoError(t, os.Chmod(dir, 0755))
				}
				require.That(t, !s.usageSettings().Available)
				for _, on := range []bool{true, false} {
					list, err := s.pluginSettings(proto.PluginSetEnabledParams{ID: "live", Enabled: on})
					require.NoError(t, err)
					require.That(t, len(list.Plugins) == 1 && list.Plugins[0].Active == on && list.Plugins[0].Enabled == on, list)
					cfg, err := LoadConfig(dir)
					require.NoError(t, err)
					require.That(t, cfg.Backends != nil && cfg.PlanUsage != nil && slices.Contains(cfg.Plugins, "live") == on, cfg)
					require.That(t, cfg.quotaEnabled() == (mode != "explicit") && slices.Contains(cfg.legacyPlugins, "planUsage") == (mode != "explicit"), cfg)
					data, err := os.ReadFile(path)
					require.That(t, err == nil && string(data) == string(marshal(state)), string(data))
				}
			}()
			require.NoError(t, os.Chmod(dir, 0700))
			s := start(false)
			defer s.Close()
			got := s.usageSettings()
			require.That(t, got.Available && got.Enabled == (mode != "explicit") && len(got.Sources) == 1 && !got.Sources[0].Enabled, got)
		})
	}
}

func TestQuotaFiltersIgnoreOtherIDs(t *testing.T) {
	source := usageSource{InstanceID: "pi", Provider: "anthropic", Item: "claude"}
	state := pluginUsageState{Disabled: []disabledUsage{{"planUsage", source}}}
	require.That(t, len(state.filters()) == 0)
	other := source
	other.Item = "other"
	state.Disabled = append(state.Disabled, disabledUsage{"quota", other})
	off := state.filters()
	require.That(t, len(off) == 1 && off[other], off)
}
