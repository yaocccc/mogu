//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func sessionContextFixture(t *testing.T) edgeFixture {
	t.Helper()
	return edgeBackendFixture(t, false, func(c *daemon.Config) {
		c.Plugins = []string{"context"}
		dir := filepath.Join(c.StateDir, "plugins")
		require.NoError(t, os.MkdirAll(dir, 0700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "context.lua"), contextScript(t), 0600))
		writeJSON(t, filepath.Join(c.StateDir, proto.DaemonConfigFile), map[string][]string{"plugins": c.Plugins})
	})
}

func runSessionContext(t *testing.T, e edgeFixture, m proto.SessionMeta) proto.PluginRunResult {
	t.Helper()
	// The catalog independently scans thread/list after session changes, even
	// for a Pi turn. Count all other Codex actions and the entire Pi journal.
	calls := func() [2]int {
		var codex int
		for _, row := range edgeRows(t, filepath.Join(e.cxHome, "fixture-counts.jsonl")) {
			if row["action"] != "thread/list" {
				codex++
			}
		}
		return [2]int{codex, len(edgeRows(t, filepath.Join(e.root, "wire.jsonl")))}
	}
	before := calls()
	cmd := proto.PluginRunParams{Name: "context.context", Session: m.Session, BindingEpoch: &m.BindingEpoch}
	r := callResult[proto.PluginRunResult](e.w, proto.MethodPluginsRun, cmd)
	after := calls()
	require.That(t, after == before, "context read changed Codex/Pi journals:", before, after)
	return r
}

func sessionContextTabs(t *testing.T, e edgeFixture, m proto.SessionMeta, private ...string) []proto.PluginPanelTab {
	t.Helper()
	r := runSessionContext(t, e, m)
	require.That(t, r.Panel != nil && r.Panel.Title == "Context" && len(r.Panel.Tabs) == 3, r)
	require.That(t, len(r.Panel.Tabs[0].Blocks) >= 4, r.Panel.Tabs[0])
	require.That(t, m.NativeID != "" && m.LogicalID != "", "expected indexed session identities")
	public := stringify(r)
	for _, marker := range append(private, m.NativeID, m.LogicalID, e.root) {
		require.That(t, !strings.Contains(public, marker), "unexpected session data in panel:", marker)
	}
	return r.Panel.Tabs
}

func TestPluginSessionCodexWire(t *testing.T) {
	e := sessionContextFixture(t)
	cold := discoveredCodex(t, e)
	blocks := sessionContextTabs(t, e, cold, "CLI input")[0].Blocks
	require.That(t, strings.HasPrefix(blocks[0].Text, "Last recorded context · codex · cold") && strings.HasPrefix(blocks[1].Text, "Used: unknown"), blocks)
	rows := blocks[3].Rows
	require.That(t, len(rows) == 3 && len(rows[1]) >= 2 && rows[1][0] == "User" && rows[1][1] == "1", rows)
	require.That(t, e.cxCount(t, "thread/resume") == 0 && e.cxCount(t, "turn/start") == 0)

	// Keep the turn open at an approval: usage and running output exist only in the stream.
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}, "streamWhilePending": true})
	const prompt = "private session prompt"
	// Keep the prompt itself below the page budget but push the first user block off the page.
	e.submit(cold.Session, e.cx, "first", prompt+strings.Repeat("x", 700), cold.SelectionVersion, "accepted")
	live := e.w.until(cold.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 1 && s.Meta.Dialogs[0].Method == "confirm" && s.Meta.Stats.ContextTokens != nil && s.Meta.Model.ID == "codex-fixture-mini"
	}).Meta
	require.That(t, live.Phase == proto.PhaseLive && live.BindingEpoch != cold.BindingEpoch)
	stale := runSessionContext(t, e, cold)
	require.That(t, stale.Panel == nil && strings.Contains(stale.Notify, "unavailable"), stale)
	tabs := sessionContextTabs(t, e, live, prompt, "CLI input", "fixture action", "progress output", "provisional answer")
	blocks = tabs[0].Blocks
	require.That(t, blocks[0].Text == "Session context · codex · live · codex-fixture-mini", blocks)
	require.That(t, strings.HasPrefix(blocks[3].Text, "Partial"), "unconfirmed stream:", blocks)
	meter := blocks[1]
	require.That(t, meter.Kind == "meter" && meter.Text == "321 / 8,192 tokens" && meter.Value == 321.0/8192, meter)
	tools := tabs[1].Items
	require.That(t, len(tools) == 1 && tools[0].Title == "bash" && strings.Contains(stringify(tools[0].Detail), "Running: 1"), tools)

	q := live.Dialogs[0]
	e.w.call(proto.MethodSessionDialog, proto.DialogResponse{Session: live.Session, Dialog: q.ID, BindingEpoch: &q.BindingEpoch, Confirmed: new(true)}, nil)
	e.await(t, "first", "completed")
	// The operation receipt can precede the authoritative history readback;
	// only settled history carries the persisted reasoning summary and answer.
	e.w.until(live.Session, 6*time.Second, func(s proto.Snapshot) bool {
		return slices.ContainsFunc(s.Items, func(i view.Item) bool { return i.Role == "thinking" && i.Thinking == "visible summary" }) &&
			slices.ContainsFunc(s.Items, func(i view.Item) bool { return i.Role == "assistant" && i.Text == "fixture answer" })
	})
	e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: live.Session}, nil)
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: live.LogicalID})
	page := callResult[proto.Snapshot](e.w, proto.MethodSessionSubscribe, proto.SessionRef{Session: o.Session.Session, MaxBytes: 1024})
	require.That(t, page.Meta.Phase == proto.PhaseCold && page.ItemBase > 0, "expected only the most recent page", page.ItemBase)
	tabs = sessionContextTabs(t, e, page.Meta, prompt, "CLI input", "fixture output", "visible summary", "fixture answer")
	blocks = tabs[0].Blocks
	require.That(t, strings.HasPrefix(blocks[0].Text, "Last recorded context · codex · cold") && blocks[1].Text == meter.Text, blocks)
	require.That(t, blocks[3].Kind == "table", "confirmed history still marked partial:", blocks)
	rows = blocks[3].Rows
	require.That(t, len(rows) > 1 && len(rows[1]) >= 2 && rows[1][0] == "User" && rows[1][1] == "2", "missing user block outside client page:", rows)
	require.That(t, strings.Contains(stringify(tabs[1].Items), "Running: 0"), tabs[1])
	require.That(t, e.cxCount(t, "thread/resume") == 1 && e.cxCount(t, "turn/start") == 1)
}

func TestPluginSessionRecordedPiWire(t *testing.T) {
	t.Setenv("MOGU_TEST_CONTEXT", "1")
	e := sessionContextFixture(t)
	const prompt = "Review the current project"
	m := e.warmPi(t, "first", prompt)
	live := e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.Stats.CacheRead == 21504
	}).Meta
	tabs := sessionContextTabs(t, e, live, prompt, "_PRIVATE", "README.md", "search-main", "Fixture prompt")
	require.That(t, tabs[0].Blocks[1].Text == "43,520 / 128,000 tokens" && tabs[1].Title == "Tools (3)", tabs)
	checkContextFixtureTabs(t, tabs)
}

func TestPluginSessionSecondaryPiWire(t *testing.T) {
	e, seed := controllerPi(t)
	e.stop()
	// Only the secondary native file declares this tool, after its first user entry.
	path := filepath.Join(e.root, "secondary", "sessions", "proj", "existing.jsonl")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, err = f.WriteString(`{"type":"message","id":"sys","parentId":"seed-u","message":{"role":"system","content":"SYSTEM_PRIVATE","toolsAdded":[{"name":"secondary_list","description":"List files"}]}}
`)
	require.NoError(t, f.Close())
	require.NoError(t, err)
	e.cfg.Plugins = []string{"context"}
	dir := filepath.Join(e.cfg.StateDir, "plugins")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "context.lua"), contextScript(t), 0600))
	restartEdge(t, &e)

	check := func(m proto.SessionMeta, phase proto.Phase, userTokens string) {
		t.Helper()
		require.That(t, m.Phase == phase && m.Source == "secondary" && m.NativeID == "seed" && m.LogicalID == seed.LogicalID && m.File == "" && m.NativeDelete, m)
		tabs := sessionContextTabs(t, e, m, "_PRIVATE", "Fixture prompt completed")
		blocks, tools := tabs[0].Blocks, tabs[1].Items
		require.That(t, blocks[2].Text == "Recorded context estimates" && len(tools) == 1 && tools[0].Title == "secondary_list", tabs)
		require.That(t, slices.ContainsFunc(blocks[3].Rows, func(row []string) bool {
			return len(row) >= 2 && row[0] == "User" && row[1] == userTokens
		}), blocks)
	}
	cold := coldEdge(t, e, seed.LogicalID)
	check(cold, proto.PhaseCold, "1")
	require.That(t, len(edgeRows(t, filepath.Join(e.root, "wire.jsonl"))) == 0, "cold context started Pi")

	e.submit(cold.Session, e.pi, "next", "LIVE_PRIVATE", cold.SelectionVersion, "accepted")
	e.await(t, "next", "completed")
	live := e.w.until(cold.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.MessageCount == cold.MessageCount+2
	}).Meta
	check(live, proto.PhaseLive, "4")

	// Rejection without a native start leaves the recorded branch current.
	e.submit(live.Session, e.pi, "reject", "/reject-steer", live.SelectionVersion, "failed")
	check(e.w.snapshot(live.Session).Meta, proto.PhaseLive, "4")
	e.w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: live.Session}, nil)

	// The native run started, but no display delta or history proof exists yet.
	e.submit(live.Session, e.pi, "held", "/controller-hold", live.SelectionVersion, "accepted")
	held := e.w.snapshot(live.Session).Meta
	require.That(t, held.Busy && held.MessageCount == live.MessageCount, held)
	tabs := sessionContextTabs(t, e, held, "secondary_list", "Recorded context estimates")
	require.That(t, strings.HasPrefix(tabs[0].Blocks[3].Text, "Partial"), tabs)

	// The next verified suffix must reuse the declaration in the original prefix.
	pid, _ := e.piCalls(t)
	e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)}, `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`, `{"type":"agent_settled"}`)
	e.await(t, "held", "completed")
	settled := e.w.until(live.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.MessageCount == live.MessageCount+2
	}).Meta
	check(settled, proto.PhaseLive, "8")

	// The writer still proves its identity and idle state, but its native
	// branch cannot be confirmed against this interrupted file.
	e.submit(live.Session, e.pi, "stop", "/controller-hold", live.SelectionVersion, "accepted")
	f, err = os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, err = f.WriteString(`{"type":"message"`)
	require.NoError(t, f.Close())
	require.NoError(t, err)
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: live.Session, BindingEpoch: &live.BindingEpoch, Operation: "stop"}, nil)
	e.await(t, "stop", "failed")
	idle := e.w.until(live.Session, 5*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy }).Meta
	require.That(t, idle.MessageCount == settled.MessageCount)
	tabs = sessionContextTabs(t, e, idle, "secondary_list", "Recorded context estimates")
	require.That(t, strings.HasPrefix(tabs[0].Blocks[3].Text, "Partial"), tabs)
}

func TestPluginSessionRoutedPiWire(t *testing.T) {
	e := sessionContextFixture(t)
	const prompt = "indexed Pi prompt"
	m := e.warmPi(t, "first", prompt)
	live := e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.Stats.ContextTokens != nil
	}).Meta
	tabs := sessionContextTabs(t, e, live, prompt)
	blocks := tabs[0].Blocks
	require.That(t, blocks[2].Text == "Mogu history estimates" && strings.Contains(stringify(tabs[2]), "Unavailable: system prompt"), tabs)
	require.That(t, blocks[0].Text == "Session context · pi · live · fixture-model" && blocks[1].Text == "200 / 200,000 tokens", blocks)
}
