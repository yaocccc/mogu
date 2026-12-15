//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func panelResponses(t *testing.T, root string) []map[string]any {
	t.Helper()
	var responses []map[string]any
	for _, row := range edgeRows(t, filepath.Join(root, "wire.jsonl")) {
		if cmd, _ := row["command"].(map[string]any); cmd["type"] == "extension_ui_response" {
			responses = append(responses, cmd)
		}
	}
	return responses
}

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
	snap := w.snapshot(i.Session)
	cmd.Session = i.Session
	require.That(t, len(snap.Meta.Dialogs) == 0)
	prompts := commands(t, f.root, "prompt")
	catalogs := commands(t, f.root, "get_commands")
	responses := len(panelResponses(t, f.root))
	require.That(t, run(w).Panel == nil, "missing epoch")
	epoch := snap.Meta.BindingEpoch + 1
	cmd.BindingEpoch = &epoch
	require.That(t, run(w).Panel == nil, "stale epoch")
	epoch--
	require.That(t, run(other).Panel == nil, "not subscribed")
	require.That(t, len(panelResponses(t, f.root)) == responses, "stale reads must not consume a slot")
	other.snapshot(i.Session)
	result := run(w)
	require.That(t, result.Panel != nil && result.Panel.Title == "Context", result)
	tabs := result.Panel.Tabs
	require.That(t, len(tabs) == 4 && tabs[0].Title == "Overview" && tabs[0].Blocks[1].Value == 0.34)
	overview := tabs[0].Blocks[3].Rows
	require.That(t, len(overview) == 5 && slices.Equal(overview[4], []string{"Active messages (52)", "≈35,700", "85.4%"}), overview)
	require.That(t, tabs[1].Title == "Tools (9)" && tabs[2].Title == "Skills (4)" && tabs[3].Title == "Messages")
	require.That(t, len(tabs[1].Items) == 9 && len(tabs[2].Items) == 4)
	tool := tabs[1].Items[0]
	require.That(t, tool.Title == "grep" && strings.Contains(tool.Detail[0].Text, "Search file contents"))
	require.That(t, len(tool.Detail[1].Rows) == 7 && tabs[2].Items[0].Detail[0].Text != "")
	messages := tabs[3].Blocks
	require.That(t, slices.Equal(messages[1].Rows[3], []string{"Tool outputs", "24", "≈21,600"}))
	require.That(t, strings.Contains(messages[4].Text, "Cache read: 21,504") && strings.Contains(messages[4].Text, "Cache write: 1,024"))
	require.That(t, commands(t, f.root, "prompt") == prompts, "snapshot sent a prompt")
	require.That(t, commands(t, f.root, "get_commands") == catalogs, "snapshot queried the command catalog")
	replies := panelResponses(t, f.root)
	require.That(t, len(replies) == responses+1 && replies[responses]["id"] == "fixture-context-1")
	// Neither the provider reply nor its startup/re-armed input is public UI.
	for _, client := range []*wire{w, other} {
		current := client.snapshot(i.Session)
		require.That(t, len(current.Meta.Dialogs) == 0)
		public := stringify(current) + stringify(client.events)
		for _, marker := range []string{"fixture-context-", "mogu:plugin-snapshot:", "pi-ui:rpc:v1:", "Search file contents"} {
			require.That(t, !strings.Contains(public, marker), marker)
		}
	}
	// Persist a turn for the cold read only after measuring snapshot traffic:
	// settling a turn can independently query Pi's command catalog.
	w.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "fixture"}, nil)
	w.until(i.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && len(s.Items) != 0 && s.Items[len(s.Items)-1].Text == "Fixture prompt completed"
	})
	w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	started := starts(t, f.root)
	cold := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	cmd.Session = cold.Session.Session
	epoch = w.snapshot(cmd.Session).Meta.BindingEpoch
	result = run(w)
	require.That(t, result.Panel == nil && strings.Contains(result.Notify, "not live"), result)
	require.That(t, starts(t, f.root) == started, "reading a snapshot must never start Pi")
}

func TestPluginPanelIdentityDrift(t *testing.T) {
	for _, when := range []string{"before", "during"} {
		t.Run(when, func(t *testing.T) {
			f := setupWith(t, "../../tests/fake_daemon_cases.py", func(c *daemon.Config) {
				c.StateDir, c.Plugins = filepath.Join(c.Cwd, "state"), []string{"demo"}
				dir := filepath.Join(c.StateDir, "plugins")
				require.NoError(t, os.MkdirAll(dir, 0700))
				const script = `return {id="demo",setup=function(api)
					api.command("read",function(ctx) ctx:notify(ctx.data and ctx.data.value or ctx.unavailable) end,{snapshot=true})
				end}`
				require.NoError(t, os.WriteFile(filepath.Join(dir, "demo.lua"), []byte(script), 0600))
			})
			w := f.connect(t)
			i := w.create()
			epoch := w.snapshot(i.Session).Meta.BindingEpoch
			// Offer a slot with a manually gated reply. The status is a stream barrier.
			f.control(t, i, `{"type":"extension_ui_request","method":"input","id":"read","title":"mogu:plugin-snapshot:v1:demo"}`,
				`{"type":"extension_ui_request","method":"setStatus","statusKey":"fence","statusText":"ready"}`)
			nextExtensionMeta(t, w, i.Session)(func(m proto.SessionMeta) bool { return m.Statuses["fence"] == "ready" })
			if when == "before" {
				f.proxy(t, map[string]any{"state": map[string]string{"sessionFile": "/private/other.jsonl"}})
			}
			id := w.send(proto.MethodPluginsRun, proto.PluginRunParams{Name: "demo.read", Session: i.Session, BindingEpoch: &epoch})
			if when == "during" {
				waitFor(t, time.Second, "provider request", func() bool { return len(panelResponses(t, f.root)) == 1 })
				var request struct{ ID string }
				require.NoError(t, json.Unmarshal([]byte(panelResponses(t, f.root)[0]["value"].(string)), &request))
				// The actor can still serve subscribers while this very Pi changes identity.
				require.That(t, w.snapshot(i.Session).Meta.BindingEpoch == epoch)
				f.proxy(t, map[string]any{"state": map[string]string{"sessionId": "private-other-id"}})
				reply := stringify(map[string]any{"id": request.ID, "result": map[string]string{"value": "private-data"}})
				f.control(t, i, stringify(map[string]string{"type": "extension_ui_request", "method": "notify", "message": "pi-ui:rpc:v1:" + reply}))
			}
			var result proto.PluginRunResult
			w.mustWait(id, &result)
			require.That(t, result.Notify == "unavailable" && result.Panel == nil, result)
			if when == "before" {
				require.That(t, len(panelResponses(t, f.root)) == 0, "request reached another session")
			}
			failed := w.snapshot(i.Session).Meta
			require.That(t, failed.Phase == proto.PhaseFailed && strings.Contains(failed.Error, "identity"), failed)
			require.That(t, !strings.Contains(failed.Error, "private") && !strings.Contains(stringify(w.events), "private"))
			gone(t, pidOf(t, i))
		})
	}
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
