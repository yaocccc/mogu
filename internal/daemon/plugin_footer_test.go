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

func (w *wire) quotaFooter() *view.QuotaFooter {
	w.t.Helper()
	return callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).QuotaFooter
}

func quotaFooterUpdates(w *wire) func() proto.UsageFooter {
	n := len(w.events)
	return func() proto.UsageFooter {
		w.t.Helper()
		for {
			if n == len(w.events) {
				w.read()
				continue
			}
			f := w.events[n]
			n++
			if f.Event == proto.EventUsageFooterChanged {
				var update proto.UsageFooter
				require.NoError(w.t, json.Unmarshal(f.Data, &update))
				if update.Footer != nil {
					require.That(w.t, update.Footer.Meters != nil, string(f.Data))
				}
				return update
			}
		}
	}
}

func (w *wire) checkUsageSettings(enabled bool) {
	w.t.Helper()
	raw := callResult[json.RawMessage](w, proto.MethodUsageSettings, nil)
	for _, secret := range usageSecrets {
		require.That(w.t, !strings.Contains(string(raw), secret), "usage.settings leaks a credential")
	}
	var settings proto.UsageSettings
	require.NoError(w.t, json.Unmarshal(raw, &settings))
	require.Thatf(w.t, settings.Available && settings.Enabled == enabled && settings.Sources != nil,
		"usage.settings: want available=true enabled=%t, got %s", enabled, raw)
}

func setupNativeQuota(t *testing.T, q *fakeQuota, interval time.Duration) (fixture, *wire) {
	t.Helper()
	dir := pluginWireDir(t)
	f := setupUsage(t, q, interval, func(c *daemon.Config) { c.StateDir = dir })
	auth := loggedIn("FAKE-CX-ACCESS", "")
	delete(auth, "anthropic")
	writeAuth(t, f.agent, auth)
	w := f.connect(t)
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, info.QuotaFooter == nil, "quota visible before enabling")
	w.checkUsageSettings(false)
	return f, w
}

func codexQuotaFooter() *view.QuotaFooter {
	return &view.QuotaFooter{Title: "QUOTA", Meters: []view.QuotaMeter{
		{Label: "Codex", Short: "⌘", Logo: "hex-knot", Percent: 80.2, ResetAt: 4000000000000},
	}, Details: []view.QuotaFooterDetail{{Label: "Codex credits", Value: "82334"}}}
}

func TestNativeQuotaFromCachedPlans(t *testing.T) {
	q := newFakeQuota(t)
	f, w := setupNativeQuota(t, q, time.Hour) // no second poll during this test
	passive := f.connect(t)
	observe := quotaFooterUpdates(passive)
	require.That(t, passive.quotaFooter() == nil && q.total() == 0)
	plans(w)
	usageEvents(w, 1)
	require.That(t, len(plans(w)) == 2 && w.quotaFooter() == nil, "usage.plans enabled the footer")
	nextFooter := quotaFooterUpdates(w)
	w.call(proto.MethodUsageSetEnabled, proto.UsageSetEnabledParams{Enabled: true}, nil)
	want := codexQuotaFooter()
	update := nextFooter()
	require.That(t, reflect.DeepEqual(update.Footer, want) && reflect.DeepEqual(w.quotaFooter(), want), update)
	require.That(t, reflect.DeepEqual(observe(), update), "peers received different footer data")
	require.That(t, q.total() == 1, "enabling should reuse cached plans")
	w.call(proto.MethodUsageSetEnabled, proto.UsageSetEnabledParams{Enabled: false}, nil)
	require.That(t, nextFooter().Footer == nil && w.quotaFooter() == nil, "quota still visible after disabling")
	require.That(t, observe().Footer == nil, "stale quota on second peer")
	p := plans(w)
	require.That(t, len(p) == 2 && p[0].Credits == nil && p[1].Credits != nil && *p[1].Credits == 82334, "disabling the footer stopped usage.plans")
	require.That(t, !hasEvent(passive.events, proto.EventUsageChanged), "event to non-subscriber")
	noSecrets(t, w)
	noSecrets(t, passive)
}

func TestNativeQuotaOverWire(t *testing.T) {
	const interval = 30 * time.Millisecond
	q := newFakeQuota(t)
	q.block = true
	f, w := setupNativeQuota(t, q, interval)
	passive := f.connect(t)
	require.That(t, passive.quotaFooter() == nil)
	select {
	case <-q.entered:
		t.Fatal("settings or daemon.info queried quota while disabled")
	case <-time.After(3 * interval):
	}
	q.mu.Lock()
	q.block = false
	q.mu.Unlock()
	require.That(t, q.total() == 0, "queried quota before enabling")

	nextFooter, observe := quotaFooterUpdates(w), quotaFooterUpdates(passive)
	check := func(want *view.QuotaFooter) {
		t.Helper()
		update := nextFooter()
		require.That(t, reflect.DeepEqual(update.Footer, want), update)
		require.That(t, reflect.DeepEqual(observe(), update), "peers received different footer data")
		for _, client := range []*wire{w, passive} {
			require.That(t, reflect.DeepEqual(client.quotaFooter(), want), "stale daemon.info footer")
		}
	}
	// No session, plugin or usage.plans subscriber starts the poll.
	w.call(proto.MethodUsageSetEnabled, proto.UsageSetEnabledParams{Enabled: true}, nil)
	want := codexQuotaFooter()
	check(want)
	require.That(t, q.count("chatgpt.com") > 0, "enabling did not query quota")
	w.checkUsageSettings(true)
	passive.checkUsageSettings(true)
	late := f.connect(t)
	require.That(t, reflect.DeepEqual(late.quotaFooter(), want), "missing footer on late connection")
	q.set("chatgpt.com", 200, strings.Replace(codexBody, "19.8", "90", 1))
	want.Meters[0].Percent, want.Meters[0].Tone = 10, "danger"
	check(want)
	// With a weekly meter, a balance-only change still updates the popover.
	q.set("chatgpt.com", 200, strings.NewReplacer("19.8", "90", "82334", "42").Replace(codexBody))
	want.Details[0].Value = "42"
	check(want)
	// A credit-only footer must still be published with meters: [], not null.
	q.set("chatgpt.com", 200, `{"credits":{"has_credits":false,"balance":"0"}}`)
	want.Meters = []view.QuotaMeter{}
	want.Details[0].Value = "0"
	check(want)
	// With no compact meters, changing just the balance still updates the footer.
	q.set("chatgpt.com", 200, `{"credits":{"unlimited":true}}`)
	want.Details[0].Value = "∞"
	check(want)
	q.set("chatgpt.com", 200, codexBody)
	want.Meters = []view.QuotaMeter{{Label: "Codex", Short: "⌘", Logo: "hex-knot", Percent: 80.2, ResetAt: 4000000000000}}
	want.Details[0].Value = "82334"
	check(want)
	passive.call(proto.MethodUsageSetEnabled, proto.UsageSetEnabledParams{Enabled: false}, nil)
	check(nil)
	w.checkUsageSettings(false)
	passive.checkUsageSettings(false)
	require.That(t, late.quotaFooter() == nil, "stale footer on late connection")
	for _, client := range []*wire{w, passive, late} {
		require.That(t, !hasEvent(client.events, proto.EventUsageChanged), "usage.changed to non-subscriber")
		noSecrets(t, client)
	}
}

func TestNativeQuotaSettingsStrict(t *testing.T) {
	q := newFakeQuota(t)
	f, w := setupNativeQuota(t, q, time.Hour)
	other := f.connect(t)
	w.fails(proto.CodeBadRequest, proto.MethodUsageSettings, map[string]bool{"enabled": true})
	for _, raw := range []string{`{}`, `{"enabled":null}`, `{"enabled":1}`, `{"Enabled":false}`, `{"enabled":true,"enabled":false}`, `{"enabled":true,"extra":0}`} {
		w.fails(proto.CodeBadRequest, proto.MethodUsageSetEnabled, json.RawMessage(raw))
	}
	for _, suffix := range []string{`}`, `,"enabled":null}`, `,"enabled":true,"enabled":false}`, `,"enabled":true,"id":"quota"}`, `,"enabled":true}`} {
		w.fails(proto.CodeBadRequest, proto.MethodUsageSetSource, json.RawMessage(`{"instanceId":"pi","provider":"anthropic","item":"claude"`+suffix))
	}
	w.checkUsageSettings(false)
	require.That(t, q.total() == 0)
	q.mu.Lock()
	q.block = true
	q.mu.Unlock()
	change := proto.UsageSetEnabledParams{Enabled: true}
	got := callResult[proto.UsageSettings](w, proto.MethodUsageSetEnabled, change)
	require.That(t, got.Available && got.Enabled && got.Sources != nil, got)
	for _, client := range []*wire{w, other} {
		client.checkUsageSettings(true)
		require.That(t, hasEvent(client.events, proto.EventUsageSettingsChanged))
		client.events = nil
	}
	w.call(proto.MethodUsageSetEnabled, change, nil)
	info := callResult[proto.DaemonInfo](other, proto.MethodDaemonInfo, nil)
	require.That(t, len(info.PluginSummaries) == 0, info)
	require.That(t, !hasEvent(other.events, proto.EventUsageSettingsChanged), "idempotent enable invalidated settings")
	other.call(proto.MethodUsageSetEnabled, proto.UsageSetEnabledParams{}, nil)
	info = callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, len(info.PluginSummaries) == 0 && hasEvent(w.events, proto.EventUsageSettingsChanged), info)
}

func TestNativeQuotaUnavailable(t *testing.T) {
	for _, mode := range []string{"flag", "invalid", "public", "no-state"} {
		t.Run(mode, func(t *testing.T) {
			dir := pluginWireDir(t)
			path := filepath.Join(dir, proto.DaemonConfigFile)
			const original = `{"planUsage":true,"backends":[]}`
			require.NoError(t, os.WriteFile(path, []byte(original), 0600))
			switch mode {
			case "invalid":
				require.NoError(t, os.WriteFile(filepath.Join(dir, "plugin-usage.json"), []byte(`{"items":[]}`), 0600))
			case "public":
				require.NoError(t, os.WriteFile(filepath.Join(dir, "plugin-usage.json"), []byte(`{"items":[],"disabled":[]}`), 0644))
				require.NoError(t, os.Chmod(filepath.Join(dir, "plugin-usage.json"), 0644))
			case "no-state":
				dir = ""
			}
			q := newFakeQuota(t)
			f := setupUsage(t, q, 20*time.Millisecond, func(c *daemon.Config) { c.StateDir, c.NoPlanUsage = dir, mode == "flag" })
			writeAuth(t, f.agent, loggedIn("FAKE-CX-ACCESS", "FAKE-CL-ACCESS"))
			w := f.connect(t)
			got := callResult[proto.UsageSettings](w, proto.MethodUsageSettings, nil)
			require.That(t, !got.Available && got.Enabled == (dir != "") && got.Sources != nil, got)
			w.fails(proto.CodeUnavailable, proto.MethodUsageSetEnabled, proto.UsageSetEnabledParams{Enabled: !got.Enabled})
			info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
			require.That(t, len(info.PluginSummaries) == 0 && info.QuotaFooter == nil, info)
			time.Sleep(55 * time.Millisecond)
			require.That(t, q.total() == 0 && !hasEvent(w.events, proto.EventUsageSettingsChanged))
			b, err := os.ReadFile(path)
			require.NoError(t, err)
			require.That(t, string(b) == original)
		})
	}
}

func TestNativeQuotaConfigAndSummaries(t *testing.T) {
	dir := pluginWireDir(t)
	writeExamplePlugin(t, dir)
	const source = `return {id="example", description="Test", onLoad=function(m)
		m.summary.register("one",{title="Summary",render=function() return {{kind="text",text="body"}} end})
	end}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "example.lua"), []byte(source), 0600))
	path := filepath.Join(dir, proto.DaemonConfigFile)
	const original = `{"PLUGINS":[],"planUsage":true,"backends":[],"listen":"127.0.0.1:8765"}`
	require.NoError(t, os.WriteFile(path, []byte(original), 0600))
	q := newFakeQuota(t)
	f := setupUsage(t, q, 30*time.Millisecond, func(c *daemon.Config) { c.StateDir = dir })
	auth := loggedIn("FAKE-CX-ACCESS", "")
	delete(auth, "anthropic")
	writeAuth(t, f.agent, auth)
	w := f.connect(t)
	w.checkUsageSettings(true)
	// Plugin writes use TryLock; let the first directory commit finish.
	eventually(t, func() bool { return q.count("chatgpt.com") > 1 })
	list := callResult[proto.PluginList](w, proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{ID: "example", Enabled: true})
	require.That(t, len(list.Plugins) == 1 && list.Plugins[0].ID == "example" && list.Plugins[0].Active, list)
	check := func(enabled bool) {
		t.Helper()
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		var file struct {
			PlanUsage         *bool
			Plugins, Backends []string
			Listen            string
		}
		require.NoError(t, json.Unmarshal(b, &file))
		require.That(t, file.PlanUsage != nil && *file.PlanUsage == enabled && slices.Equal(file.Plugins, []string{"example"}) && file.Backends != nil && file.Listen == "127.0.0.1:8765" && strings.Contains(string(b), `"PLUGINS"`), string(b))
	}
	check(true)
	require.NoError(t, f.s.Reload())
	summaries := []proto.PluginSummary{
		{ID: "example.one", Title: "Summary"},
	}
	checkDisplay := func(footer *view.QuotaFooter) {
		t.Helper()
		eventually(t, func() bool {
			info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
			return slices.Equal(info.PluginSummaries, summaries) && reflect.DeepEqual(info.QuotaFooter, footer)
		})
	}
	checkDisplay(codexQuotaFooter())
	// A rejected config edit must not clear live demand, summaries or the
	// last published footer, nor overwrite the operator's invalid edit.
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	const invalid = `{"planUsage":false,"PLANUSAGE":true}`
	require.NoError(t, os.WriteFile(path, []byte(invalid), 0600))
	w.events = nil
	w.fails(proto.CodeBackend, proto.MethodUsageSetEnabled, proto.UsageSetEnabledParams{})
	got := callResult[proto.UsageSettings](w, proto.MethodUsageSettings, nil)
	require.That(t, !got.Available && got.Enabled, got)
	checkDisplay(codexQuotaFooter())
	unchanged, err := os.ReadFile(path)
	require.NoError(t, err)
	require.That(t, string(unchanged) == invalid && !hasEvent(w.events, proto.EventUsageSettingsChanged))
	require.NoError(t, os.WriteFile(path, before, 0600))
	w.call(proto.MethodUsageSetEnabled, proto.UsageSetEnabledParams{}, nil)
	check(false)
	checkDisplay(nil)
	require.That(t, !hasEvent(w.events, proto.EventPluginsChanged), "quota switch republished plugin registrations")
}
