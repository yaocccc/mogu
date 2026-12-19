//go:build linux

package daemon_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/plugin"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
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

func panelCommands(t *testing.T, root string) []string {
	t.Helper()
	var types []string
	for _, row := range edgeRows(t, filepath.Join(root, "wire.jsonl")) {
		if cmd, ok := row["command"].(map[string]any); ok {
			types = append(types, cmd["type"].(string))
		}
	}
	return types
}

func checkPanelBindings(t *testing.T, w, other *wire, cmd proto.PluginRunParams) {
	t.Helper()
	check := func(client *wire, epoch *uint64, reason string) {
		t.Helper()
		cmd.BindingEpoch = epoch
		r := callResult[proto.PluginRunResult](client, proto.MethodPluginsRun, cmd)
		require.That(t, r.Open == nil && strings.Contains(r.Notify, "unavailable"), reason, r)
	}
	epoch := *cmd.BindingEpoch
	check(w, nil, "missing epoch")
	check(w, new(epoch+1), "stale epoch")
	check(other, &epoch, "not subscribed")
}

func contextScript(t *testing.T) []byte {
	t.Helper()
	script, err := os.ReadFile("../../examples/plugins/context.lua")
	require.NoError(t, err)
	return script
}

func TestPluginPanelOverWire(t *testing.T) {
	t.Setenv("MOGU_TEST_CONTEXT", "1")
	f := extensionFixture(t, "context", contextScript(t))
	require.NoError(t, os.MkdirAll(f.agent, 0700))
	const models = `{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":128000}]}}}`
	require.NoError(t, os.WriteFile(filepath.Join(f.agent, "models.json"), []byte(models), 0600))
	w, other := f.connect(t), f.connect(t)
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, slices.Contains(info.Features, proto.FeaturePluginBlocks) && slices.Contains(info.Features, proto.FeaturePluginPanels))
	b := info.PluginBindings["header.ctx_stat"]
	require.That(t, b.Command == "context.context" && b.ID != "", b)
	cmd := proto.PluginRunParams{Name: b.Command, Binding: b.ID, Blocks: true}
	run := func() proto.PluginRunResult {
		return callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, cmd)
	}
	require.That(t, strings.Contains(run().Notify, "Select a session"))
	_, err := os.Stat(filepath.Join(f.root, "wire.jsonl"))
	require.That(t, os.IsNotExist(err))
	i := w.create()
	w.snapshot(i.Session)
	entries, stats := commands(t, f.root, "get_entries"), commands(t, f.root, "get_session_stats")
	const prompt = "Review the current project"
	w.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: prompt}, nil)
	live := w.until(i.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.Stats.CacheRead == 21504 && len(s.Items) != 0 && s.Items[len(s.Items)-1].Text == "Fixture prompt completed"
	})
	require.That(t, commands(t, f.root, "get_entries") > entries && commands(t, f.root, "get_session_stats") > stats)
	log, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
	require.NoError(t, err)
	require.That(t, !strings.Contains(string(log), "mogu:plugin-snapshot:"), "unexpected snapshot provider")
	require.That(t, len(panelResponses(t, f.root)) == 0 && len(live.Meta.Dialogs) == 0)

	check := func(s proto.Snapshot, title string) {
		t.Helper()
		before := panelCommands(t, f.root)
		cmd.Session, cmd.BindingEpoch = s.Meta.Session, &s.Meta.BindingEpoch
		checkPanelBindings(t, w, other, cmd)
		result := run()
		require.That(t, result.Open != nil && result.Open.Container == "modal" && result.Open.Title == "Context" && result.Panel == nil && result.Notify == "", result)
		legacy := callResult[map[string]string](w, proto.MethodPluginsRun, proto.PluginRunParams{Name: cmd.Name, Session: cmd.Session, BindingEpoch: cmd.BindingEpoch})
		require.That(t, len(legacy) == 1 && strings.Contains(legacy["notify"], "43,520 / 128,000 tokens") && strings.Contains(legacy["notify"], "Read the contents of a file."), legacy)
		tabs := result.Open.Blocks[0].Tabs
		require.That(t, len(tabs) == 3 && tabs[0].Title == "Overview" && tabs[1].Title == "Tools (3)" && tabs[2].Title == "History", tabs)
		blocks := tabs[0].Blocks
		require.That(t, blocks[0].Text == title+" · fixture-model", blocks)
		require.That(t, blocks[1].Kind == "meter" && blocks[1].Label == "43,520 / 128,000 tokens" && blocks[1].Percent != nil && *blocks[1].Percent == 34, blocks)
		checkContextFixtureTabs(t, tabs)
		public := stringify(result) + legacy["notify"]
		for _, private := range []string{prompt, "project layout", "inspect the project", "Fixture prompt",
			"search-main", "README.md", "src/main.go", "Directory not found", "Run the test", "TODO", "arguments",
			"SYSTEM_PRIVATE", "INSTRUCTIONS_PRIVATE", "SKILL_PRIVATE", "PATH_PRIVATE", "SCHEMA_PRIVATE",
			"AGENTS.md", "properties", "parameters", "Unavailable: system prompt", i.File, i.NativeID, f.root} {
			require.That(t, !strings.Contains(public, private), private)
		}
		after := panelCommands(t, f.root)
		require.That(t, slices.Equal(before, after), before, after)
	}
	check(live, "Session context · pi · live")
	w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	started := starts(t, f.root)
	cold := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	check(w.snapshot(cold.Session.Session), "Last recorded context · pi · cold")
	require.That(t, starts(t, f.root) == started, "reading a snapshot must never start Pi")
}

func checkContextFixtureTabs(t *testing.T, tabs []view.DisplayTab) {
	t.Helper()
	blocks := tabs[0].Blocks
	require.That(t, blocks[2].Text == "Recorded context estimates", blocks)
	rows := blocks[3].Table
	require.That(t, slices.EqualFunc(rows, [][]string{
		{"Category", "Est. tokens", "Share"},
		{"System prompt", "11", "4%"},
		{"Instructions", "18", "6.6%"},
		{"Skills", "15", "5.5%"},
		{"Tool definitions", "154", "56.6%"},
		{"User", "7", "2.6%"},
		{"Assistant", "13", "4.8%"},
		{"Thinking", "8", "2.9%"},
		{"Tool calls", "26", "9.6%"},
		{"Tool output", "20", "7.4%"},
		{"Total", "272", "100%"},
	}, slices.Equal), rows)
	// One assistant record projects to text, thinking and three tool blocks.
	// Each call and result pair counts once. Shares use 69, not the window.
	require.That(t, tabs[2].Blocks[0].Text == "Mogu history estimates")
	rows = tabs[2].Blocks[1].Table
	require.That(t, slices.EqualFunc(rows, [][]string{
		{"Category", "Blocks", "Est. tokens", "Share"},
		{"User", "1", "7", "10.1%"},
		{"Assistant", "2", "13", "18.8%"},
		{"Thinking", "1", "8", "11.6%"},
		{"Tools", "3", "41", "59.4%"},
		{"Total", "7", "69", "100%"},
	}, slices.Equal), rows)
	items := tabs[1].Blocks[1].Rows
	require.That(t, len(items) == 3, items)
	for i, want := range []struct{ name, cost, description string }{
		{"grep", "59", "Search file contents for a pattern and show matching lines."},
		{"read", "41", "Read the contents of a file."},
		{"write", "54", "Create a file or replace its contents."},
	} {
		item := items[i]
		require.That(t, item.Spans[0].Text == want.name && item.Meta[0].Text == "Def ≈"+want.cost, item)
		desc := item.Blocks[0]
		require.That(t, desc.Kind == "text" && desc.Text == want.description && desc.Spans == nil, desc)
		require.That(t, item.Blocks[1].Text == "Recorded definition: ≈"+want.cost+" tokens" && item.Blocks[2].Text == "History", item)
	}
	require.That(t, items[0].Blocks[3].Text == "Blocks: 2\nEst. tokens: 29" && items[0].Blocks[4].Text == "Errors: 1\nRunning: 0", items)
	require.That(t, items[1].Blocks[3].Text == "Blocks: 1\nEst. tokens: 12" && items[1].Blocks[4].Text == "Errors: 0\nRunning: 0", items)
	require.That(t, len(items[2].Blocks) == 4 && items[2].Blocks[3].Text == "No observed tool blocks.", items)
	history := stringify(tabs[2])
	require.That(t, strings.Contains(history, "Cache read: 21,504") && strings.Contains(history, "Cache write: 1,024"), history)
}

func TestPluginPanelSessionGrantOverWire(t *testing.T) {
	t.Setenv("MOGU_TEST_CONTEXT", "1")
	f := extensionFixture(t, "probe", []byte(`return {id="probe", description="Test", onLoad=function(api)
		local function check(ctx)
			if not ctx.data then ctx:notify("missing"); return end
			ctx:notify(ctx.data.recorded and "recorded" or "stats")
		end
		api.command("stats",check,{snapshot="session"})
		api.command("full",check,{snapshot="context"})
	end}`))
	w := f.connect(t)
	i := w.create()
	w.snapshot(i.Session)
	w.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "Check grants"}, nil)
	m := w.until(i.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.Stats.CacheRead == 21504
	}).Meta
	before := panelCommands(t, f.root)
	for name, want := range map[string]string{"probe.stats": "stats", "probe.full": "recorded"} {
		cmd := proto.PluginRunParams{Name: name, Session: i.Session, BindingEpoch: &m.BindingEpoch}
		got := callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, cmd)
		require.That(t, got.Notify == want, name, got)
	}
	require.That(t, slices.Equal(before, panelCommands(t, f.root)))
}

// Wait for the status patch following the private snapshot slot offer.
func waitPanelOffer(t *testing.T, w *wire, session string) {
	t.Helper()
	for seen := 0; ; seen++ {
		for seen == len(w.events) {
			w.read()
		}
		e := w.events[seen]
		require.That(t, e.Event != proto.EventSessionNotify, "slot escaped as a notice")
		if e.Event != proto.EventSessionPatch {
			continue
		}
		var p proto.Patch
		require.NoError(t, json.Unmarshal(e.Data, &p))
		if p.Session == session && p.Meta != nil && p.Meta.Statuses["fence"] == "ready" {
			return
		}
	}
}

func TestPluginPanelLegacyProvider(t *testing.T) {
	// Same plugin and command ID, but only this old registration asks Pi.
	f := extensionFixture(t, "context", []byte(`return {id="context", description="Test", onLoad=function(api)
		api.command("context",function(ctx) ctx:notify(ctx.data and ctx.data.value or ctx.unavailable) end,{snapshot=true})
	end}`))
	w, other := f.connect(t), f.connect(t)
	i := w.create()
	epoch := w.snapshot(i.Session).Meta.BindingEpoch
	cmd := proto.PluginRunParams{Name: "context.context", Session: i.Session, BindingEpoch: &epoch}
	const offer = `{"type":"extension_ui_request","method":"input","id":"fixture-context-1","title":"mogu:plugin-snapshot:v1:context"}`
	f.control(t, i, offer, `{"type":"extension_ui_request","method":"setStatus","statusKey":"fence","statusText":"ready"}`)
	waitPanelOffer(t, w, i.Session)
	before := panelCommands(t, f.root)
	checkPanelBindings(t, w, other, cmd)
	require.That(t, slices.Equal(before, panelCommands(t, f.root)), "invalid binding reached Pi")
	other.snapshot(i.Session)
	id := w.send(proto.MethodPluginsRun, cmd)
	waitFor(t, time.Second, "provider request", func() bool { return len(panelResponses(t, f.root)) == 1 })
	slot := panelResponses(t, f.root)[0]
	require.That(t, slot["id"] == "fixture-context-1")
	var request struct{ ID, Method string }
	require.NoError(t, json.Unmarshal([]byte(slot["value"].(string)), &request))
	require.That(t, request.Method == "snapshot" && request.ID != "")
	reply := stringify(map[string]any{"id": request.ID, "result": map[string]string{"value": "private-data"}})
	f.control(t, i, strings.Replace(offer, "context-1", "context-2", 1),
		stringify(map[string]string{"type": "extension_ui_request", "method": "notify", "message": "pi-ui:rpc:v1:" + reply}))
	var result proto.PluginRunResult
	w.mustWait(id, &result)
	require.That(t, result.Notify == "private-data" && result.Open == nil && result.Panel == nil, result)
	after := panelCommands(t, f.root)
	require.That(t, !slices.Contains(after[len(before):], "prompt") && !slices.Contains(after[len(before):], "get_commands"), after)
	require.That(t, len(panelResponses(t, f.root)) == 1)
	// Neither the reply nor the offered or re-armed slot is public UI.
	for _, client := range []*wire{w, other} {
		current := client.snapshot(i.Session)
		require.That(t, len(current.Meta.Dialogs) == 0)
		public := stringify(current) + stringify(client.events)
		for _, marker := range []string{"fixture-context-", "mogu:plugin-snapshot:", "pi-ui:rpc:v1:", "private-data"} {
			require.That(t, !strings.Contains(public, marker), marker)
		}
	}
	w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	started := starts(t, f.root)
	cold := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	cmd.Session = cold.Session.Session
	epoch = w.snapshot(cmd.Session).Meta.BindingEpoch
	result = callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, cmd)
	require.That(t, result.Open == nil && result.Panel == nil && result.Notify == "not_live", result)
	require.That(t, starts(t, f.root) == started)
}

func TestPluginPanelContextReadings(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "plugins"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", "context.lua"), contextScript(t), 0600))
	m := plugin.New(dir, nil)
	t.Cleanup(m.Close)
	require.NoError(t, m.Reload([]string{"context"}))
	run := func(fields string) []view.DisplayTab {
		t.Helper()
		result, err := m.RunWithSnapshot(t.Context(), "context.context", "", func(_ context.Context, id string, source plugin.SnapshotSource) (json.RawMessage, string) {
			require.That(t, id == "context" && source == plugin.SnapshotContext)
			return json.RawMessage(`{"driver":"codex","phase":"cold",` + fields + `}`), ""
		})
		require.NoError(t, err)
		var open view.PluginView
		require.NoError(t, json.Unmarshal([]byte(result.Open), &open))
		return open.Blocks[0].Tabs
	}
	for _, tc := range []struct{ fields, want string }{
		{`"partial":false`, "Used: unknown"},
		{`"contextWindow":128000`, "Used: unknown · Window: 128,000 tokens"},
		{`"usedTokens":0`, "Used: 0 tokens"},
		{`"usedTokens":0,"contextWindow":0`, "Used: 0 tokens · Window: 0 tokens"},
		{`"contextPercent":0`, "Used: 0%"},
		{`"contextPercent":34.5`, "Used: 34.5%"},
		{`"usedTokens":125,"contextWindow":100`, "125 / 100 tokens · Over window (125%)"},
		{`"usedTokens":1234567890123`, "Used: 1,234,567,890,123 tokens"},
		{`"usedTokens":9223372036854775807`, "Used: 9.2234e18 tokens"},
	} {
		tabs := run(`"groups":{},"tools":[],` + tc.fields)
		b := tabs[0].Blocks[1]
		got := b.Text
		if len(b.Spans) != 0 {
			require.That(t, len(b.Spans) == 1 && b.Spans[0].Tone == "warning", b)
			got = b.Spans[0].Text
		}
		require.That(t, b.Kind == "text" && got == tc.want, tc.fields, b)
		require.That(t, !strings.Contains(stringify(tabs), "Cache") && len(tabs[1].Blocks) == 1 && tabs[1].Blocks[0].Kind == "text")
	}
	tabs := run(`"usedTokens":0,"contextWindow":100,"partial":true,"cacheWrite":5,
		"groups":{"user":{"count":0,"tokens":0},"assistant":{"count":0,"tokens":0},"thinking":{"count":0,"tokens":0},
			"tool":{"count":2,"tokens":7},"other":{"count":0,"tokens":0}},
		"tools":[{"count":2,"tokens":7,"running":1,"errors":0}]`)
	b := tabs[0].Blocks
	require.That(t, b[0].Text == "Last recorded context · codex · cold")
	require.That(t, b[1].Kind == "meter" && b[1].Percent != nil && *b[1].Percent == 0 && b[1].Label == "0 / 100 tokens")
	require.That(t, strings.Contains(b[3].Spans[0].Text, "Partial") && len(b[3].Spans) == 1 && b[3].Spans[0].Tone == "warning")
	item := tabs[1].Blocks[1].Rows[0]
	require.That(t, item.Spans[0].Text == "Unnamed / grouped" && strings.Contains(item.Blocks[1].Text, "Running: 1"))
	history := stringify(tabs[2])
	require.That(t, strings.Contains(history, "Cache write: 5") && !strings.Contains(history, "Cache read"))
	require.That(t, strings.Contains(history, "Unavailable: system prompt") && strings.Contains(history, "tools seen in this history"))

	tabs = run(`"groups":{},"tools":[],"recorded":{"categories":{}}`)
	require.That(t, tabs[0].Blocks[3].Text == "No recorded estimates." && tabs[1].Title == "Tools")
	require.That(t, !strings.Contains(stringify(tabs), "Unavailable: system prompt"))
	tabs = run(`"groups":{},"tools":[],"recorded":{"categories":{"tools":0},"tools":[{"name":"custom","tokens":0}]}`)
	require.That(t, slices.Equal(tabs[0].Blocks[3].Table[2], []string{"Total", "0", "—"}))
	item = tabs[1].Blocks[1].Rows[0]
	require.That(t, item.Spans[0].Text == "custom" && item.Meta[0].Text == "Def ≈0" && item.Blocks[0].Text == "No recorded description.", item)
	require.That(t, item.Blocks[3].Text == "No observed tool blocks." && !strings.Contains(stringify(item), "Errors:"))

	tabs = run(`"groups":{"tool":{"count":1,"tokens":4},"user":{"count":0,"tokens":0},"assistant":{"count":0,"tokens":0},
			"thinking":{"count":0,"tokens":0},"other":{"count":0,"tokens":0}},
		"tools":[{"name":"Build","count":1,"tokens":4,"running":1,"errors":0}],
		"recorded":{"partial":true,"categories":{"extensions":2,"compacted":3,"other":0},
		"tools":[{"name":"build","tokens":6,"description":"**Build** <app> [go](run)"}]}`)
	b = tabs[0].Blocks
	require.That(t, b[3].Spans[0].Tone == "warning" && strings.Contains(b[3].Spans[0].Text, "Partial"), b)
	require.That(t, slices.EqualFunc(b[4].Table[1:], [][]string{
		{"Extensions", "2", "40%"}, {"Summaries", "3", "60%"}, {"Other", "0", "0%"}, {"Total", "5", "100%"},
	}, slices.Equal), b)
	require.That(t, tabs[1].Blocks[0].Spans[0].Tone == "warning" && tabs[2].Blocks[1].Kind == "table")
	items := tabs[1].Blocks[1].Rows
	require.That(t, len(items) == 2 && items[0].Spans[0].Text == "build" && items[1].Spans[0].Text == "Build", items)
	desc := items[0].Blocks[0]
	require.That(t, desc.Text == "**Build** <app> [go](run)" && desc.Kind == "text" && desc.Spans == nil, desc)
	require.That(t, items[1].Meta[0].Text == "Hist ≈4" && strings.Contains(items[1].Blocks[0].Text, "History only") &&
		strings.Contains(items[1].Blocks[2].Text, "Running: 1"), items)
}

func TestPluginPanelIdentityDrift(t *testing.T) {
	for _, when := range []string{"before", "during"} {
		t.Run(when, func(t *testing.T) {
			f := setupWith(t, "../../tests/fake_daemon_cases.py", func(c *daemon.Config) {
				c.StateDir, c.Plugins = filepath.Join(c.Cwd, "state"), []string{"demo"}
				dir := filepath.Join(c.StateDir, "plugins")
				require.NoError(t, os.MkdirAll(dir, 0700))
				const script = `return {id="demo", description="Test", onLoad=function(api)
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
			waitPanelOffer(t, w, i.Session)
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
			require.That(t, result.Notify == "unavailable" && result.Open == nil && result.Panel == nil, result)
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
	f := extensionFixture(t, "demo", []byte(`return {id="demo", description="Test", onLoad=function(api)
		api.command("open",function(ctx)
			local n=(api.state.read().n or 0)+1
			api.state.save({n=n})
			if ctx.args=="legacy" then ctx:panel({title="private"}) return end
			if ctx.args=="empty" then ctx:open({kind="modal",title="Menu",blocks={}}) return end
			ctx:open({kind="modal",title="Menu",blocks={{kind=ctx.args,text="Hello"}}})
		end)
		api.command("count",function(ctx) ctx:notify(tostring(api.state.read().n or 0)) end)
	end}`))
	w := f.connect(t)
	count := func(want string) {
		t.Helper()
		r := callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "demo.count"})
		require.That(t, r.Notify == want, r)
	}
	reload := proto.PluginReloadParams{ID: "demo"}
	cmd := proto.PluginRunParams{Name: "demo.open", Args: "text", Blocks: true}
	r := callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, cmd)
	require.That(t, r.Open != nil && r.Open.Title == "Menu" && r.Panel == nil)
	count("1")
	// An invalid view staged the counter first, yet fails before commit.
	for _, args := range []string{"script", "empty", "legacy"} {
		cmd.Args = args
		e := w.wait(w.send(proto.MethodPluginsRun, cmd), nil)
		require.That(t, e != nil && e.Code == proto.CodeBackend, args, e)
		if args == "legacy" {
			require.That(t, strings.Contains(e.Message, "ctx:panel") && strings.Contains(e.Message, "ctx:open") && !strings.Contains(e.Message, "private"), e)
		} else {
			require.That(t, e.Message == "invalid display blocks", e)
		}
		count("1")
		callResult[proto.PluginList](w, proto.MethodPluginsReload, reload)
		count("1")
	}
	cmd.Args = "text"
	r = callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, cmd)
	require.That(t, r.Open != nil && r.Open.Title == "Menu" && r.Panel == nil)
	callResult[proto.PluginList](w, proto.MethodPluginsReload, reload)
	count("2")
}
