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

// Echo the snapshot fields through a test-only command so the wire tests
// inspect what Lua actually receives, without depending on an example plugin.
const snapshotProbe = `return {id="probe", description="Test", onLoad=function(api)
	api.command("inspect", function(ctx)
		if not ctx.data then ctx:notify(ctx.unavailable); return end
		local rows = {}
		local function visit(prefix, data)
			for k, v in pairs(data) do
				local key = prefix .. k
				if type(v) == "table" then visit(key .. ".", v)
				else rows[#rows + 1] = {key, tostring(v)} end
			end
		end
		visit("", ctx.data)
		ctx:open({kind="modal", title="Snapshot", blocks={{kind="table", table=rows}}})
	end, {snapshot="context"})
end}`

func snapshotFields(t *testing.T, r proto.PluginRunResult) map[string]string {
	t.Helper()
	require.That(t, r.Notify == "" && r.Open != nil && r.Open.Container == "modal" && len(r.Open.Blocks) == 1, r)
	fields := make(map[string]string)
	for _, row := range r.Open.Blocks[0].Table {
		fields[row[0]] = row[1]
	}
	return fields
}

func TestPluginPanelOverWire(t *testing.T) {
	t.Setenv("MOGU_TEST_CONTEXT", "1")
	f := extensionFixture(t, "probe", []byte(snapshotProbe))
	require.NoError(t, os.MkdirAll(f.agent, 0700))
	const models = `{"providers":{"test":{"models":[{"id":"fixture-model","contextWindow":128000}]}}}`
	require.NoError(t, os.WriteFile(filepath.Join(f.agent, "models.json"), []byte(models), 0600))
	w, other := f.connect(t), f.connect(t)
	cmd := proto.PluginRunParams{Name: "probe.inspect"}
	run := func() proto.PluginRunResult {
		return callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, cmd)
	}
	require.That(t, run().Notify == "no_session")
	_, err := os.Stat(filepath.Join(f.root, "wire.jsonl"))
	require.That(t, os.IsNotExist(err))
	i := w.create()
	w.snapshot(i.Session)
	entries, stats := commands(t, f.root, "get_entries"), commands(t, f.root, "get_session_stats")
	const prompt = "Review the current project"
	w.turn(i, prompt)
	live := w.until(i.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.Stats.CacheRead == 21504 && len(s.Items) != 0 && s.Items[len(s.Items)-1].Text == "Fixture prompt completed"
	})
	require.That(t, commands(t, f.root, "get_entries") > entries && commands(t, f.root, "get_session_stats") > stats)
	log, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
	require.NoError(t, err)
	require.That(t, !strings.Contains(string(log), "mogu:plugin-snapshot:"), "unexpected snapshot provider")
	require.That(t, len(panelResponses(t, f.root)) == 0 && len(live.Meta.Dialogs) == 0)

	check := func(s proto.Snapshot, phase string) {
		t.Helper()
		before := panelCommands(t, f.root)
		cmd.Session, cmd.BindingEpoch = s.Meta.Session, &s.Meta.BindingEpoch
		checkPanelBindings(t, w, other, cmd)
		result := run()
		fields := snapshotFields(t, result)
		require.That(t, fields["driver"] == "pi" && fields["phase"] == phase && fields["model"] == "fixture-model", fields)
		checkRecordedFields(t, fields)
		public := stringify(result)
		require.That(t, strings.Contains(public, "Read the contents of a file."), public)
		for _, private := range []string{prompt, "project layout", "inspect the project", "Fixture prompt",
			"search-main", "README.md", "src/main.go", "Directory not found", "Run the test", "TODO", "arguments",
			"SYSTEM_PRIVATE", "INSTRUCTIONS_PRIVATE", "SKILL_PRIVATE", "PATH_PRIVATE", "SCHEMA_PRIVATE",
			"AGENTS.md", "properties", "parameters", "Unavailable: system prompt", i.File, i.NativeID, f.root} {
			require.That(t, !strings.Contains(public, private), private)
		}
		after := panelCommands(t, f.root)
		require.That(t, slices.Equal(before, after), before, after)
	}
	check(live, "live")
	w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session}, nil)
	started := starts(t, f.root)
	cold := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID})
	check(w.snapshot(cold.Session.Session), "cold")
	require.That(t, starts(t, f.root) == started, "reading a snapshot must never start Pi")
}

func checkRecordedFields(t *testing.T, fields map[string]string) {
	t.Helper()
	for key, want := range map[string]string{
		"usedTokens": "43520", "contextWindow": "128000", "contextPercent": "34",
		"cacheRead": "21504", "cacheWrite": "1024",
		"recorded.categories.system": "11", "recorded.categories.instructions": "18",
		"recorded.categories.skills": "15", "recorded.categories.tools": "154",
		"recorded.categories.user": "7", "recorded.categories.assistant": "13", "recorded.categories.thinking": "8",
		"recorded.categories.calls": "26", "recorded.categories.output": "20",
		"recorded.tools.1.name": "grep", "recorded.tools.1.tokens": "59",
		"recorded.tools.1.description": "Search file contents for a pattern and show matching lines.",
		"recorded.tools.2.name":        "read", "recorded.tools.2.tokens": "41",
		"recorded.tools.2.description": "Read the contents of a file.",
		"recorded.tools.3.name":        "write", "recorded.tools.3.tokens": "54",
		"recorded.tools.3.description": "Create a file or replace its contents.",
		"groups.user.count":            "1", "groups.user.tokens": "7",
		"groups.assistant.count": "2", "groups.assistant.tokens": "13",
		"groups.thinking.count": "1", "groups.thinking.tokens": "8",
		"groups.tool.count": "3", "groups.tool.tokens": "41",
		"tools.1.name": "grep", "tools.1.count": "2", "tools.1.tokens": "29", "tools.1.errors": "1", "tools.1.running": "0",
		"tools.2.name": "read", "tools.2.count": "1", "tools.2.tokens": "12", "tools.2.errors": "0", "tools.2.running": "0",
	} {
		require.Thatf(t, fields[key] == want, "%s: got %q, want %q", key, fields[key], want)
	}
	require.That(t, fields["recorded.tools.4.name"] == "" && fields["tools.3.name"] == "", fields)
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
	w.turn(i, "Check grants")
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
	cmd := proto.PluginRunParams{Name: "demo.open", Args: "text"}
	r := callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, cmd)
	require.That(t, r.Open != nil && r.Open.Title == "Menu")
	count("1")
	// An invalid view staged the counter first, yet fails before commit.
	for _, args := range []string{"script", "empty", "legacy"} {
		cmd.Args = args
		e := w.wait(w.send(proto.MethodPluginsRun, cmd), nil)
		require.That(t, e != nil && e.Code == proto.CodeBackend, args, e)
		if args == "legacy" {
			require.That(t, e.Message == "Lua execution failed", e)
		} else {
			require.That(t, e.Message == "invalid display blocks", e)
		}
		count("1")
		callResult[proto.PluginList](w, proto.MethodPluginsReload, reload)
		count("1")
	}
	cmd.Args = "text"
	r = callResult[proto.PluginRunResult](w, proto.MethodPluginsRun, cmd)
	require.That(t, r.Open != nil && r.Open.Title == "Menu")
	callResult[proto.PluginList](w, proto.MethodPluginsReload, reload)
	count("2")
}
