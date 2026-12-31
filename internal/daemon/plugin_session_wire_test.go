//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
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
	return edgeBackendFixture(t, func(c *daemon.Config) {
		c.Plugins = []string{"probe"}
		dir := filepath.Join(c.StateDir, "plugins")
		require.NoError(t, os.MkdirAll(dir, 0700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "probe.lua"), []byte(snapshotProbe), 0600))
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
	cmd := proto.PluginRunParams{Name: "probe.inspect", Session: m.Session, BindingEpoch: &m.BindingEpoch}
	r := callResult[proto.PluginRunResult](e.w, proto.MethodPluginsRun, cmd)
	after := calls()
	require.That(t, after == before, "context read changed Codex/Pi journals:", before, after)
	return r
}

func sessionFields(t *testing.T, e edgeFixture, m proto.SessionMeta, private ...string) map[string]string {
	t.Helper()
	r := runSessionContext(t, e, m)
	require.That(t, m.NativeID != "" && m.LogicalID != "", "expected indexed session identities")
	public := stringify(r)
	for _, marker := range append(private, m.NativeID, m.LogicalID, e.root) {
		require.That(t, !strings.Contains(public, marker), "unexpected session data in view:", marker)
	}
	return snapshotFields(t, r)
}

func TestPluginSessionCodexWire(t *testing.T) {
	e := sessionContextFixture(t)
	cold := discoveredCodex(t, e)
	fields := sessionFields(t, e, cold, "CLI input")
	require.That(t, fields["driver"] == "codex" && fields["phase"] == "cold" && fields["usedTokens"] == "", fields)
	require.That(t, fields["groups.user.count"] == "1", fields)
	require.That(t, e.cxCount(t, "thread/resume") == 0 && e.cxCount(t, "turn/start") == 0)

	// Keep the turn open at an approval: usage and running output exist only in the stream.
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}, "streamWhilePending": true})
	const prompt = "private session prompt"
	// Keep the prompt itself below the page budget but push the first user block off the page.
	e.submit(cold.Session, e.cx, "first", prompt+strings.Repeat("x", 700), "accepted")
	live := e.w.until(cold.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 1 && s.Meta.Dialogs[0].Method == "confirm" && s.Meta.Stats.ContextTokens != nil && s.Meta.Model.ID == "codex-fixture-mini"
	}).Meta
	require.That(t, live.Phase == proto.PhaseLive && live.BindingEpoch != cold.BindingEpoch)
	stale := runSessionContext(t, e, cold)
	require.That(t, stale.Open == nil && strings.Contains(stale.Notify, "unavailable"), stale)
	fields = sessionFields(t, e, live, prompt, "CLI input", "fixture action", "progress output", "provisional answer")
	require.That(t, fields["driver"] == "codex" && fields["phase"] == "live" && fields["model"] == "codex-fixture-mini", fields)
	require.That(t, fields["partial"] == "true", "unconfirmed stream:", fields)
	require.That(t, fields["usedTokens"] == "321" && fields["contextWindow"] == "8192", fields)
	require.That(t, fields["tools.1.name"] == "bash" && fields["tools.1.running"] == "1" && fields["tools.2.name"] == "", fields)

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
	fields = sessionFields(t, e, page.Meta, prompt, "CLI input", "fixture output", "visible summary", "fixture answer")
	require.That(t, fields["driver"] == "codex" && fields["phase"] == "cold" && fields["usedTokens"] == "321" && fields["contextWindow"] == "8192", fields)
	require.That(t, fields["partial"] == "", "confirmed history still marked partial:", fields)
	require.That(t, fields["groups.user.count"] == "2", "missing user block outside client page:", fields)
	require.That(t, fields["tools.1.running"] == "0", fields)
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
	checkRecordedFields(t, sessionFields(t, e, live, prompt, "_PRIVATE", "README.md", "search-main", "Fixture prompt"))
}

// Stats and history are read independently after settlement. A stats reply
// identical to the previous one need not publish a patch. Wait for the fixture
// to journal both replies before measuring all traffic across plugins.run.
func contextRefreshReplies(t *testing.T, e edgeFixture, wantEntries int) bool {
	t.Helper()
	stats, entries := false, 0
	for _, row := range slices.Backward(edgeRows(t, filepath.Join(e.root, "wire.jsonl"))) {
		ev, _ := row["event"].(map[string]any)
		if ev["type"] == "agent_start" {
			return stats && entries >= wantEntries
		}
		switch ev["command"] {
		case "get_session_stats":
			stats = true
		case "get_entries":
			entries++
		}
	}
	return false
}

func TestPluginSessionSecondaryPiWire(t *testing.T) {
	// Persist both holds and start the runs, without a live user block.
	t.Setenv("MOGU_TEST_SILENT_CONTROLLER_HOLD", "1")
	e, seed := controllerPi(t)
	e.stop()
	// Only the secondary native file declares this tool, after its first user entry.
	path := filepath.Join(e.root, "secondary", "sessions", "proj", "existing.jsonl")
	appendNativeFixture(t, path, `{"type":"message","id":"sys","parentId":"seed-u","message":{"role":"system","content":"SYSTEM_PRIVATE","toolsAdded":[{"name":"secondary_list","description":"List files"}]}}
`)
	e.cfg.Plugins = []string{"probe"}
	dir := filepath.Join(e.cfg.StateDir, "plugins")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "probe.lua"), []byte(snapshotProbe), 0600))
	restartEdge(t, &e)

	check := func(m proto.SessionMeta, phase proto.Phase, userTokens string) {
		t.Helper()
		require.That(t, m.Phase == phase && m.Source == "secondary" && m.NativeID == "seed" && m.LogicalID == seed.LogicalID && m.File == "" && m.NativeDelete, m)
		fields := sessionFields(t, e, m, "_PRIVATE", "Fixture prompt completed")
		require.That(t, fields["recorded.tools.1.name"] == "secondary_list" && fields["recorded.tools.2.name"] == "", fields)
		require.That(t, fields["recorded.categories.user"] == userTokens, fields)
	}
	cold := coldEdge(t, e, seed.LogicalID)
	check(cold, proto.PhaseCold, "1")
	require.That(t, len(edgeRows(t, filepath.Join(e.root, "wire.jsonl"))) == 0, "cold context started Pi")

	e.submitCompleted(t, cold.Session, e.pi, "next", "LIVE_PRIVATE")
	live := e.w.until(cold.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.MessageCount == cold.MessageCount+2 &&
			s.Meta.Actions.Commands && s.Meta.Actions.Compact &&
			e.s.SessionRefreshIdle(cold.Session) && contextRefreshReplies(t, e, 1)
	}).Meta
	check(live, proto.PhaseLive, "4")

	// Rejection without a native start leaves the recorded branch current.
	e.submit(live.Session, e.pi, "reject", "/reject-prompt", "failed")
	// The failed receipt precedes the asynchronous restoration of Pi actions.
	// Wait for that revision before the plugin captures its snapshot twice.
	rejected := e.w.until(live.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return len(s.Meta.PendingOperations) == 0 && !s.Meta.Busy && s.Meta.Actions.Commands && s.Meta.Actions.Compact
	}).Meta
	check(rejected, proto.PhaseLive, "4")

	// The native run started, but no display delta or history proof exists yet.
	// writeBound invalidates delivery evidence before fencing Pi settings, so
	// wait for both agent_start (Working.Active) and the async presentation
	// reload (Actions.Fork + active receipt) to publish before the snapshot captures
	// the snapshot twice.
	e.submit(live.Session, e.pi, "held", "/controller-hold", "accepted")
	held := e.w.until(live.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && s.Meta.Working.Active && s.Meta.MessageCount == live.MessageCount &&
			s.Meta.Actions.Fork && len(s.Meta.PendingOperations) == 1 && s.Meta.PendingOperations[0].OperationID == "held" && s.Meta.PendingOperations[0].State == "accepted"
	}).Meta
	fields := sessionFields(t, e, held, "secondary_list")
	require.That(t, fields["partial"] == "true" && fields["recorded.categories.user"] == "", fields)

	// The next verified suffix must reuse the declaration in the original prefix.
	e.control(t, e.piControlRef(t), `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`, `{"type":"agent_settled"}`)
	e.await(t, "held", "completed")
	settled := e.w.until(live.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.MessageCount == live.MessageCount+2 &&
			s.Meta.Actions.Commands && s.Meta.Actions.Compact &&
			e.s.SessionRefreshIdle(live.Session) && contextRefreshReplies(t, e, 1)
	}).Meta
	check(settled, proto.PhaseLive, "8")

	// The writer still proves its identity and idle state, but its native
	// branch cannot be confirmed against this interrupted file.
	e.submit(live.Session, e.pi, "stop", "/controller-hold", "accepted")
	// Prompt acceptance bypasses Pi's event queue; wait for agent_start before aborting.
	stop := e.activePiMeta(live.Session)
	require.That(t, stop.PendingOperations[0].OperationID == "stop" && stop.BindingEpoch == live.BindingEpoch, stop.PendingOperations)
	appendNativeFixture(t, path, `{"type":"message"`)
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: live.Session, BindingEpoch: &live.BindingEpoch, Operation: "stop"}, nil)
	e.await(t, "stop", "failed")
	// The failed proof retries once; no verified history will be published, so
	// pendingHistorySeq stays non-zero (keeping the snapshot partial). Wait for
	// settlement, async presentation restoration, and both proof replies.
	idle := e.w.until(live.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && !s.Meta.Working.Active && len(s.Meta.PendingOperations) == 0 &&
			s.Meta.Actions.Commands && s.Meta.Actions.Compact &&
			contextRefreshReplies(t, e, 2)
	}).Meta
	require.That(t, idle.MessageCount == settled.MessageCount)
	fields = sessionFields(t, e, idle, "secondary_list")
	require.That(t, fields["partial"] == "true" && fields["recorded.categories.user"] == "", fields)
}

func TestPluginSessionRoutedPiWire(t *testing.T) {
	e := sessionContextFixture(t)
	const prompt = "indexed Pi prompt"
	m := e.warmPi(t, "first", prompt)
	live := e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.Stats.ContextTokens != nil &&
			e.s.SessionRefreshIdle(m.Session) && contextRefreshReplies(t, e, 1)
	}).Meta
	fields := sessionFields(t, e, live, prompt)
	require.That(t, fields["recorded.categories.system"] == "" && fields["groups.user.count"] == "1", fields)
	require.That(t, fields["driver"] == "pi" && fields["phase"] == "live" && fields["model"] == "fixture-model", fields)
	require.That(t, fields["usedTokens"] == "200" && fields["contextWindow"] == "200000", fields)
}
