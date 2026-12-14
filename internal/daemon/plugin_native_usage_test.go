//go:build linux

package daemon_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// nativeUsageServer answers only account/rateLimits/read and logs each call;
// every other request (e.g. discovery) fails, so nothing else can supply data.
const nativeUsageServer = `#!/usr/bin/env python3
import json, os, sys
home = os.environ['CODEX_HOME']
with open(os.path.join(home, 'limits.json')) as f:
    limits = json.load(f)
for line in sys.stdin:
    frame = json.loads(line)
    if 'id' not in frame:
        continue
    method = frame['method']
    if method == 'initialize':
        print(json.dumps({'id':frame['id'], 'result':{'codexHome':home, 'userAgent':'test'}}), flush=True)
    elif method == 'account/rateLimits/read':
        with open(os.path.join(home, 'calls.log'), 'a') as log:
            print(json.dumps(frame['params']), file=log)
        print(json.dumps({'id':frame['id'], 'result':limits}), flush=True)
    else:
        print(json.dumps({'id':frame['id'], 'error':{'code':-32601, 'message':'unsupported'}}), flush=True)
`

// The legacy view carries the 5h window and a zero balance; the multi-bucket
// view has the same bucket with only the weekly window. One response must
// yield three separate rows, without any other usage consumer.
const nativeLimits = `{
 "rateLimits":{"limitId":"codex","limitName":null,
  "primary":{"usedPercent":40,"windowDurationMins":300,"resetsAt":4000000000},
  "secondary":null,
  "credits":{"hasCredits":false,"unlimited":false,"balance":"0"}},
 "rateLimitsByLimitId":{"codex":{"limitId":"codex","limitName":null,"primary":null,
  "secondary":{"usedPercent":25,"windowDurationMins":10080,"resetsAt":4000000600},
  "credits":null}}}`

func TestNativeCodexPlanUsage(t *testing.T) {
	root := t.TempDir()
	home, cx, cwd, state := filepath.Join(root, "home"), filepath.Join(root, "cx"), filepath.Join(root, "work"), filepath.Join(root, "state")
	for _, p := range []string{home, cx, cwd, state, filepath.Join(state, "plugins")} {
		require.NoError(t, os.Mkdir(p, 0700))
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", cx)
	src, err := os.ReadFile("../../examples/plugins/planUsage.lua")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(state, "plugins", "planUsage.lua"), src, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(cx, "limits.json"), []byte(nativeLimits), 0600))
	bin := filepath.Join(root, "fake-codex")
	require.NoError(t, os.WriteFile(bin, []byte(nativeUsageServer), 0700))
	d, err := codex.New(codex.Config{Bin: bin, Home: cx})
	require.NoError(t, err)
	reg, err := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "codex", Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	s, err := daemon.New(daemon.Config{Token: "secret", StateDir: state, Cwd: cwd, AgentDir: filepath.Join(home, "agent"),
		Backends: reg, Plugins: []string{"planUsage"}})
	require.NoError(t, err)
	srv := httptest.NewServer(s.LocalHandler())
	t.Cleanup(func() { s.Close(); srv.Close() })
	f := fixture{root, filepath.Join(home, "agent"), "ws" + strings.TrimPrefix(srv.URL, "http") + proto.WSPath, s}
	calls := func() int {
		b, err := os.ReadFile(filepath.Join(cx, "calls.log"))
		if os.IsNotExist(err) {
			return 0
		}
		require.NoError(t, err)
		require.That(t, strings.Count(string(b), "{}\n") == strings.Count(string(b), "\n"), "unexpected params", string(b))
		return strings.Count(string(b), "\n")
	}

	w := f.connect(t)
	info := func() *view.PluginFooter {
		return callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).PluginFooter
	}
	n := 0
	// footer waits for the next plugins.sidebarChanged (unless daemon.info
	// already has want) and checks daemon.info agrees.
	footer := func(want *view.PluginFooter) {
		t.Helper()
		for !reflect.DeepEqual(info(), want) {
			for ; ; n++ {
				if n == len(w.events) {
					w.read()
				}
				if w.events[n].Event == proto.EventPluginSidebarChanged {
					n++
					break
				}
			}
		}
	}
	title, titleZh := "Plan usage · remaining", "套餐用量 · 剩余"
	weekly := view.PluginMeter{Label: "Codex 7d", Short: "7d", Percent: 75, ResetAt: 4000000600000}
	fiveHours := view.PluginFooterDetail{Label: "Codex 5h", Value: "60%", ResetAt: 4000000000000}
	credits := view.PluginFooterDetail{Label: "Codex credits", Value: "0"}
	// The enabled plugin alone starts the first read: no usage.plans yet.
	footer(&view.PluginFooter{Title: title, TitleZh: titleZh, Meters: []view.PluginMeter{weekly},
		Details: []view.PluginFooterDetail{fiveHours, credits}})
	require.That(t, calls() == 1, "expected one shared request", calls())

	list := callResult[proto.PluginList](w, proto.MethodPluginsList, nil)
	got := map[string]proto.PluginUsageSource{}
	for _, s := range list.UsageSources {
		got[s.Item] = s
	}
	want := map[string]proto.PluginUsageSource{
		"codex.primary":   {ID: "planUsage", InstanceID: "cx", Provider: "openai-codex", Item: "codex.primary", Label: "cx-codex-5h", Enabled: true},
		"codex.secondary": {ID: "planUsage", InstanceID: "cx", Provider: "openai-codex", Item: "codex.secondary", Label: "cx-codex-7d", Enabled: true},
		"codex.credits":   {ID: "planUsage", InstanceID: "cx", Provider: "openai-codex", Item: "codex.credits", Label: "cx-codex-credits", Enabled: true},
	}
	require.That(t, len(list.UsageSources) == 3 && reflect.DeepEqual(got, want), list.UsageSources)

	rows := plans(w)
	byItem := map[string]view.PlanQuota{}
	for _, p := range rows {
		byItem[p.Item] = p
	}
	require.That(t, len(rows) == 3 && len(byItem) == 3, rows)
	five, week, bal := byItem["codex.primary"], byItem["codex.secondary"], byItem["codex.credits"]
	require.That(t, five.WindowMinutes == 300 && float(five.RemainingPercent) == 60 && five.Credits == nil, five)
	require.That(t, week.WindowMinutes == 10080 && float(week.RemainingPercent) == 75 && week.Credits == nil, week)
	require.That(t, bal.RemainingPercent == nil && bal.Credits != nil && *bal.Credits == 0 && !bal.UnlimitedCredits, bal)
	for _, p := range rows {
		require.That(t, p.InstanceID == "cx" && p.Provider == "openai-codex", p)
	}
	require.That(t, calls() == 1, "usage.plans or listing caused another request", calls())

	set := func(item string, enabled bool) {
		t.Helper()
		callResult[proto.PluginList](w, proto.MethodPluginsSetUsageSource, proto.PluginSetUsageSourceParams{
			ID: "planUsage", InstanceID: "cx", Provider: "openai-codex", Item: item, Enabled: enabled})
	}
	// Turning off the weekly meter keeps the hover-only rows.
	set("codex.secondary", false)
	footer(&view.PluginFooter{Title: title, TitleZh: titleZh, Meters: []view.PluginMeter{},
		Details: []view.PluginFooterDetail{fiveHours, credits}})
	// Turning off one hover row keeps the weekly meter and the other row.
	set("codex.secondary", true)
	set("codex.credits", false)
	footer(&view.PluginFooter{Title: title, TitleZh: titleZh, Meters: []view.PluginMeter{weekly},
		Details: []view.PluginFooterDetail{fiveHours}})
	require.That(t, len(plans(w)) == 3, "plugin preferences filtered usage.plans")
	require.That(t, calls() == 1, "preference changes refetched", calls())
	noSecrets(t, w)

	var saved struct{ Disabled []map[string]string }
	b, err := os.ReadFile(filepath.Join(state, "plugin-usage.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &saved))
	require.That(t, len(saved.Disabled) == 1 && saved.Disabled[0]["item"] == "codex.credits", string(b))
}
