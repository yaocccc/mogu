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

const agyUsageWireScript = `#!/usr/bin/env python3
import json, os, sys

assert sys.argv[1:] == ["usage", "--json"], f"unexpected argv: {sys.argv}"
log_path = os.environ["AGY_WIRE_USAGE_LOG"]
with open(log_path, "a", encoding="utf-8") as f:
    f.write(json.dumps({"argv": sys.argv[1:]}) + "\n")

with open(os.environ["AGY_WIRE_USAGE_BODY"], "r", encoding="utf-8") as f:
    sys.stdout.write(f.read())
    sys.stdout.flush()
`

const agyUsageWireBody = `{
  "status": "SUCCESS",
  "command": {
    "name": "usage",
    "data": {
      "groups": [
        {
          "name": "Gemini Models",
          "buckets": [
            {"id": "gemini-5h", "window": "5h", "remaining_fraction": 0.85, "reset_time": "2026-12-25T15:00:00Z"},
            {"id": "gemini-weekly", "window": "weekly", "remaining_fraction": 0.72, "reset_time": "2026-12-31T00:00:00Z"}
          ]
        },
        {
          "name": "Claude and GPT models",
          "buckets": [
            {"id": "3p-5h", "window": "5h", "remaining_fraction": 1, "disabled": true},
            {"id": "3p-weekly", "window": "weekly", "remaining_fraction": 0, "reset_time": "2026-12-29T12:00:00Z"}
          ]
        }
      ]
    }
  }
}`

func TestNativeAgyPlanUsageDaemonControls(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	defaultRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	customRoot := filepath.Join(base, "other-home", ".gemini", "antigravity-cli")
	cwd := filepath.Join(base, "work")
	state := filepath.Join(base, "state")
	for _, p := range []string{defaultRoot, customRoot, cwd, state} {
		require.NoError(t, os.MkdirAll(p, 0o700))
	}
	t.Setenv("HOME", home)

	bodyPath := filepath.Join(base, "usage.json")
	logDefault := filepath.Join(base, "calls-default.jsonl")
	logCustom := filepath.Join(base, "calls-custom.jsonl")
	require.NoError(t, os.WriteFile(bodyPath, []byte(agyUsageWireBody), 0o600))
	t.Setenv("AGY_WIRE_USAGE_BODY", bodyPath)

	writeBin := func(name, logPath string) string {
		p := filepath.Join(base, name)
		script := strings.ReplaceAll(agyUsageWireScript, `os.environ["AGY_WIRE_USAGE_LOG"]`, `"`+logPath+`"`)
		require.NoError(t, os.WriteFile(p, []byte(script), 0o700))
		return p
	}
	binDefault := writeBin("fake-agy-default", logDefault)
	binCustom := writeBin("fake-agy-custom", logCustom)

	countCalls := func(path string) int {
		b, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			return 0
		}
		require.NoError(t, err)
		return strings.Count(string(b), "\n")
	}

	// 1. --no-plan-usage blocks both built-in tracking and direct usage.plans subscribers.
	t.Run("no_plan_usage", func(t *testing.T) {
		noState := filepath.Join(base, "state-no-usage")
		require.NoError(t, os.MkdirAll(noState, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(noState, proto.DaemonConfigFile), []byte(`{"planUsage":true}`), 0o600))
		f, srv := fixture{}.listen(t, daemon.Config{
			Token:       "secret",
			StateDir:    noState,
			Cwd:         cwd,
			NoPlanUsage: true,
			BackendConfigs: []daemon.BackendConfig{
				{ID: "agy", Driver: "agy", Enabled: true, Bin: binDefault, Root: defaultRoot},
			},
		})
		defer func() { _ = f.s.Close(); srv.Close() }()

		w := f.connect(t)
		got := plans(w)
		settings := callResult[proto.UsageSettings](w, proto.MethodUsageSettings, nil)
		require.That(t, len(got) == 0 && !settings.Available && f.s.UsageActiveCount() == 0 && countCalls(logDefault) == 0, got, settings, countCalls(logDefault))
	})

	// 2. Built-in planUsage=true, source toggles, usage.plans sharing, and custom-root isolation.
	require.NoError(t, os.WriteFile(filepath.Join(state, proto.DaemonConfigFile), []byte(`{"planUsage":true}`), 0o600))
	f, srv := fixture{}.listen(t, daemon.Config{
		Token:    "secret",
		StateDir: state,
		Cwd:      cwd,
		BackendConfigs: []daemon.BackendConfig{
			{ID: "agy", Driver: "agy", Enabled: true, Bin: binDefault, Root: defaultRoot},
			{ID: "agy-custom", Driver: "agy", Enabled: true, Bin: binCustom, Root: customRoot},
		},
	})
	defer func() { _ = f.s.Close(); srv.Close() }()

	w := f.connect(t)
	n := 0
	waitFooter := func(want *view.PluginFooter) {
		t.Helper()
		for !reflect.DeepEqual(w.quotaFooter(), want) {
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

	r5h := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC).UnixMilli()
	rGemWeek := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC).UnixMilli()
	r3pWeek := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC).UnixMilli()

	gemWeek := view.PluginMeter{Label: "Gemini Models 7d", Short: "✦", Logo: "four-spark", Percent: 72, ResetAt: rGemWeek}
	tpWeek := view.PluginMeter{Label: "Claude and GPT models 7d", Short: "△", Logo: "rising-arch", Percent: 0, Tone: "danger", ResetAt: r3pWeek}
	gem5h := view.PluginFooterDetail{Label: "Gemini Models 5h", Value: "85%", ResetAt: r5h}

	waitFooter(&view.PluginFooter{
		Title:   "QUOTA",
		Meters:  []view.PluginMeter{gemWeek, tpWeek},
		Details: []view.PluginFooterDetail{gem5h},
	})
	require.That(t, countCalls(logDefault) == 1, "expected 1 shared poll", countCalls(logDefault))
	require.That(t, countCalls(logCustom) == 0, "custom-root instance must fail closed without running agy", countCalls(logCustom))

	// usage.settings lists all 3 enabled buckets under provider "antigravity".
	list := callResult[proto.UsageSettings](w, proto.MethodUsageSettings, nil)
	gotSources := map[string]proto.UsageSource{}
	for _, s := range list.Sources {
		gotSources[s.Item] = s
	}
	wantSources := map[string]proto.UsageSource{
		"gemini-5h":     {InstanceID: "agy", Provider: "antigravity", Item: "gemini-5h", Label: "agy-gemini-models-5h", Enabled: true},
		"gemini-weekly": {InstanceID: "agy", Provider: "antigravity", Item: "gemini-weekly", Label: "agy-gemini-models-7d", Enabled: true},
		"3p-weekly":     {InstanceID: "agy", Provider: "antigravity", Item: "3p-weekly", Label: "agy-claude-and-gpt-models-7d", Enabled: true},
	}
	require.That(t, list.Available && list.Enabled && reflect.DeepEqual(gotSources, wantSources), list)

	// Direct usage.plans subscription shares the cached snapshot without re-polling.
	rows := plans(w)
	require.That(t, len(rows) == 3 && countCalls(logDefault) == 1, rows, countCalls(logDefault))
	for _, row := range rows {
		require.That(t, row.InstanceID == "agy" && row.Provider == "antigravity", row)
	}
	// Antigravity CLI does not implement AccountProvider.
	accts := callResult[proto.Accounts](w, proto.MethodAccountsList, nil)
	require.That(t, len(accts.Accounts) == 0, accts)

	// Disabling one source filters the footer, persists to plugin-usage.json, and leaves usage.plans unfiltered.
	callResult[proto.UsageSettings](w, proto.MethodUsageSetSource, proto.UsageSetSourceParams{
		InstanceID: "agy", Provider: "antigravity", Item: "3p-weekly", Enabled: false,
	})
	waitFooter(&view.PluginFooter{
		Title:   "QUOTA",
		Meters:  []view.PluginMeter{gemWeek},
		Details: []view.PluginFooterDetail{gem5h},
	})
	require.That(t, len(plans(w)) == 3 && countCalls(logDefault) == 1, countCalls(logDefault))

	var saved struct{ Disabled []map[string]string }
	b, err := os.ReadFile(filepath.Join(state, "plugin-usage.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &saved))
	require.That(t, len(saved.Disabled) == 1 && saved.Disabled[0]["provider"] == "antigravity" && saved.Disabled[0]["item"] == "3p-weekly", string(b))

	// 3. Direct usage.plans subscriber works even when planUsage=false.
	t.Run("direct_subscriber_when_disabled", func(t *testing.T) {
		subLog := filepath.Join(base, "calls-sub.jsonl")
		subBin := writeBin("fake-agy-sub", subLog)
		subState := filepath.Join(base, "state-sub")
		require.NoError(t, os.MkdirAll(subState, 0o700))

		cfg2 := daemon.Config{
			Token:    "secret",
			StateDir: subState,
			Cwd:      cwd,
			BackendConfigs: []daemon.BackendConfig{
				{ID: "agy", Driver: "agy", Enabled: true, Bin: subBin, Root: defaultRoot},
			},
		}
		daemon.SetConfigUsage(&cfg2, nil, 10*time.Millisecond)
		f2, srv2 := fixture{}.listen(t, cfg2)
		defer func() { _ = f2.s.Close(); srv2.Close() }()

		w2 := f2.connect(t)
		callResult[proto.DaemonInfo](w2, proto.MethodDaemonInfo, nil)
		require.That(t, f2.s.UsageActiveCount() == 0 && countCalls(subLog) == 0, "polled with planUsage=false and no subscriber")

		require.That(t, len(plans(w2)) == 0, "first reply precedes first poll")
		ev := usageEvents(w2, 1)[0].Plans
		require.That(t, len(ev) == 3 && ev[0].Provider == "antigravity" && ev[0].Item == "gemini-5h", ev)
		require.That(t, countCalls(subLog) >= 1, "subscriber did not trigger poll")
	})
}
