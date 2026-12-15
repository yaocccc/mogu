//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPluginPanelOverWire(t *testing.T) {
	t.Setenv("MOGU_TEST_CONTEXT", "1")
	script, err := os.ReadFile("../../examples/plugins/context.lua")
	require.NoError(t, err)
	f := extensionFixture(t, "context", script)
	w, other := f.connect(t), f.connect(t)
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, slices.Contains(info.Features, proto.FeaturePluginPanels))
	cmd := proto.PluginRunParams{Name: "context.context"}
	run := func(client *wire) proto.PluginRunResult {
		return callResult[proto.PluginRunResult](client, proto.MethodPluginsRun, cmd)
	}
	require.That(t, run(w).Notify != "")
	_, err = os.Stat(filepath.Join(f.root, "wire.jsonl"))
	require.That(t, os.IsNotExist(err))
	i := w.create()
	w.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "fixture"}, nil)
	w.until(i.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && len(s.Items) != 0 && s.Items[len(s.Items)-1].Text == "Fixture prompt completed"
	})
	snap := w.snapshot(i.Session)
	cmd.Session = i.Session
	prompts := commands(t, f.root, "prompt")
	require.That(t, run(w).Panel == nil, "missing epoch")
	epoch := snap.Meta.BindingEpoch + 1
	cmd.BindingEpoch = &epoch
	require.That(t, run(w).Panel == nil, "stale epoch")
	epoch--
	require.That(t, run(other).Panel == nil, "not subscribed")
	require.That(t, commands(t, f.root, "prompt") == prompts, "stale reads must not reach Pi")
	other.snapshot(i.Session)
	result := run(w)
	require.That(t, result.Panel != nil && result.Panel.Title == "Context", result)
	tabs := result.Panel.Tabs
	require.That(t, len(tabs) >= 3 && tabs[0].Blocks[1].Value == 0.34)
	require.That(t, len(tabs[1].Items) == 9 && len(tabs[2].Items) == 4)
	tool := tabs[1].Items[0]
	require.That(t, tool.Title == "grep" && strings.Contains(tool.Detail[0].Text, "Search file contents"))
	require.That(t, len(tool.Detail[1].Rows) == 7 && tabs[2].Items[0].Detail[0].Text != "")
	require.That(t, commands(t, f.root, "prompt") == prompts+1)
	// Flush the other subscriber's events. A panel isn't a status widget,
	// extension notification, message or a durable part of either snapshot.
	require.That(t, !strings.Contains(stringify(other.snapshot(i.Session)), "Search file contents"))
	for _, e := range other.events {
		require.That(t, !strings.Contains(string(e.Data), "Search file contents"))
	}
	w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	started := starts(t, f.root)
	cold := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	cmd.Session = cold.Session.Session
	epoch = w.snapshot(cmd.Session).Meta.BindingEpoch
	result = run(w)
	require.That(t, result.Panel == nil && strings.Contains(result.Notify, "not live"), result)
	require.That(t, starts(t, f.root) == started, "reading a snapshot must never start Pi")
}

func TestPluginPanelInvalidAndLocal(t *testing.T) {
	f := extensionFixture(t, "demo", []byte(`return {id="demo",setup=function(api)
		api.command("open",function(ctx)
			ctx:panel({title="Menu",tabs={{title="Tab",blocks={{kind=ctx.args,text="Hello"}}}}})
		end)
	end}`))
	w := f.connect(t)
	cmd := proto.PluginRunParams{Name: "demo.open", Args: "script"}
	w.fails(proto.CodeBackend, proto.MethodPluginsRun, cmd)
	cmd.Args = "text"
	r := callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, cmd)
	require.That(t, r.Panel != nil && r.Panel.Title == "Menu")
}
