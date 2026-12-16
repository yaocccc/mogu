//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPluginQuotaOverWire(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	src, err := os.ReadFile("../../examples/plugins/quota.lua")
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "quota.lua"), src, 0600))
	fs := newFakeScan()
	fs.gate = make(chan struct{}) // hold the ordinary subscriber's history scan
	t.Cleanup(daemon.SetDashboard(fs.scan, nil, time.Hour))
	q := newFakeQuota(t)
	f := setupUsage(t, q, 30*time.Millisecond, func(c *daemon.Config) { c.StateDir = dir })
	auth := loggedIn("FAKE-CX-ACCESS", "")
	delete(auth, "anthropic")
	writeAuth(t, f.agent, auth)
	w := f.connect(t)
	info := func() *view.PluginFooter {
		return callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).PluginFooter
	}
	passive := f.connect(t)
	first := callResult[view.Dashboard](passive, proto.MethodDashboardSubscribe, proto.DashboardSubscribeParams{Passive: true})
	require.That(t, len(first.PluginMeters) == 0 && q.count("chatgpt.com") == 0, first)
	plans(w)
	usageEvents(w, 1)
	require.That(t, len(plans(w)) == 2 && info() == nil, "usage without plugin should not populate the footer")

	reload := func(config string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, proto.DaemonConfigFile), []byte(config), 0600))
		require.NoError(t, f.s.Reload())
	}
	n := len(w.events)
	check := func(want *view.PluginFooter) {
		t.Helper()
		for {
			if n == len(w.events) {
				w.read()
				continue
			}
			e := w.events[n]
			n++
			if e.Event != proto.EventPluginSidebarChanged {
				continue
			}
			var update proto.PluginSidebar
			require.NoError(t, json.Unmarshal(e.Data, &update))
			require.That(t, update.Items != nil && len(update.Items) == 0 && reflect.DeepEqual(update.Footer, want), string(e.Data))
			require.That(t, reflect.DeepEqual(info(), want), "stale daemon.info footer")
			return
		}
	}
	nextMeters := func(client *wire, after uint64, want *view.PluginFooter) uint64 {
		t.Helper()
		d, _ := nextDashboard(client, 0, func(d view.Dashboard) bool { return d.Revision > after })
		var expected []view.PluginMeterCard
		if want != nil && len(want.Meters) > 0 {
			expected = []view.PluginMeterCard{{ID: "quota", Title: want.Title, TitleZh: want.TitleZh,
				Popover: "hover", Meters: want.Meters, Details: want.Details}}
		}
		require.That(t, reflect.DeepEqual(d.PluginMeters, expected), d)
		return d.Revision
	}
	reload(`{"plugins":["quota"]}`)
	want := &view.PluginFooter{Title: "QUOTA", Meters: []view.PluginMeter{
		{Label: "Codex", Short: "Cx", Percent: 80.2, ResetAt: 4000000000000},
	}, Details: []view.PluginFooterDetail{{Label: "Codex credits", Value: "82334"}}}
	check(want) // Already cached, with no subsequent usage change.
	rev := nextMeters(passive, first.Revision, want)
	require.That(t, fs.count() == 0, "passive meter updates triggered history")
	full := f.connect(t)
	initial := subscribeDashboard(full)
	require.That(t, initial.Revision == rev && len(initial.PluginMeters) == 1 && reflect.DeepEqual(initial.PluginMeters[0].Meters, want.Meters), initial)
	fs.waitStart(t)
	nextBoth := func(want *view.PluginFooter) {
		t.Helper()
		previous := rev
		rev = nextMeters(passive, previous, want)
		require.That(t, nextMeters(full, previous, want) == rev, "subscribers received different meter revisions")
	}
	q.set("chatgpt.com", 200, strings.Replace(codexBody, "19.8", "90", 1))
	want.Meters[0].Percent, want.Meters[0].Tone = 10, "danger"
	check(want)
	nextBoth(want)
	// With a weekly meter, a balance-only change updates both popovers.
	q.set("chatgpt.com", 200, strings.NewReplacer("19.8", "90", "82334", "42").Replace(codexBody))
	want.Details[0].Value = "42"
	check(want)
	nextBoth(want)
	// A credit-only footer must still be published with meters: [], not null.
	q.set("chatgpt.com", 200, `{"credits":{"has_credits":false,"balance":"0"}}`)
	want.Meters = []view.PluginMeter{}
	want.Details[0].Value = "0"
	check(want)
	nextBoth(want)
	// With no compact meters, changing just the balance still invalidates
	// the sidebar. It must not create a Dashboard revision.
	q.set("chatgpt.com", 200, `{"credits":{"unlimited":true}}`)
	want.Details[0].Value = "∞"
	check(want)
	q.set("chatgpt.com", 200, codexBody)
	want.Meters = []view.PluginMeter{{Label: "Codex", Short: "Cx", Percent: 80.2, ResetAt: 4000000000000}}
	want.Details[0].Value = "82334"
	check(want)
	nextBoth(want)
	reload(`{}`)
	check(nil)
	nextBoth(nil)
	require.That(t, fs.count() == 1 && len(dashboardEvents(w)) == 0, "extra scan or Dashboard event to non-subscriber")
	for _, client := range []*wire{passive, full} {
		for _, e := range client.events {
			require.That(t, e.Event != proto.EventUsageChanged, "Dashboard implicitly subscribed to usage")
		}
		noSecrets(t, client)
	}
	p := plans(w)
	require.That(t, len(p) == 2 && p[0].Credits == nil && p[1].Credits != nil && *p[1].Credits == 82334, "unloading the footer stopped usage.plans")
	noSecrets(t, w)
}
