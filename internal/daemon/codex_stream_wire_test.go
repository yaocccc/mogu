//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func codexStreamConfig(t *testing.T, script string) (daemon.Config, string, *codex.Driver) {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "mogu-e2e.")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(root) })
	home, cx, cwd := filepath.Join(root, "home"), filepath.Join(root, "cx"), filepath.Join(root, "work")
	for _, p := range []string{home, cx, cwd} {
		require.NoError(t, os.Mkdir(p, 0700))
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", cx)
	bin, err := filepath.Abs(script)
	require.NoError(t, err)
	d, err := codex.New(codex.Config{Bin: bin, Home: cx})
	require.NoError(t, err)
	cfg := daemon.Config{Token: "secret", StateDir: filepath.Join(root, "state"), Cwd: cwd, AgentDir: filepath.Join(home, "agent"), NoPlanUsage: true}
	return cfg, cx, d
}

func codexStreamSource() *captureRouteFake {
	return &captureRouteFake{drivertest.New(drivertest.Config{Namespace: "source", PublicHistory: []string{"source question", "source answer"}, ContextBytes: 65536, Models: []driver.Model{{Provider: "p", ID: "A"}}}), make(chan driver.Binding, 2)}
}

// The native peer withholds assistant/tool deltas from thread/read until the
// client answers its second request. A terminal-only implementation cannot pass.
func TestMultiBackendCodexStreamWire(t *testing.T) {
	for _, mode := range []string{"single", "mixed", "unverified"} {
		t.Run(mode, func(t *testing.T) {
			mixed, unverified := mode != "single", mode == "unverified"
			cfg, cx, d := codexStreamConfig(t, "../../tests/fake_codex_app_server.py")
			writeJSON(t, filepath.Join(cx, "fixture.json"), map[string]any{"requests": []string{"input", "command"}, "streamWhilePending": true, "mismatchedStreamInput": unverified})
			src := codexStreamSource()
			instances := []driver.Instance{{ID: "cx", Kind: "codex", Driver: d, Health: driver.Ready, Capabilities: driver.Capabilities{Images: true, Approval: true, SetModel: true}}}
			if mixed {
				instances = append(instances, driver.Instance{ID: "source", Kind: "fake", Driver: src, Health: driver.Ready})
			}
			reg, e := driver.NewRegistry(instances...)
			require.NoError(t, e)
			cfg.Backends = reg
			f, stop := legacyRecoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			preview := callResult[proto.ModelsPreviewResult](w, "models.preview", map[string]string{"cwd": cfg.Cwd})
			from := routeIDFor(preview, "source", "")
			route := routeIDFor(preview, "cx", "codex-fixture")
			require.That(t, route != "" && (!mixed || from != ""), preview)
			first := route
			if mixed {
				first = from
			}
			o := callResult[proto.SessionOpened](w, "session.new", map[string]string{"cwd": cfg.Cwd, "creationId": "create", "routeId": first})
			h := o.Session.Session
			snap := w.snapshot(h)
			id := snap.Meta.LogicalID
			version := snap.Meta.SelectionVersion
			var op proto.OperationStatus
			if mixed {
				w.call("session.submit", proto.SubmitParams{Session: h, OperationID: "one", Text: "source question", RouteID: from, ExpectedSelectionVersion: &version, Intent: "next"}, &op)
				b := <-src.opened
				require.NoError(t, src.AppendAssistant(b.Source().Key, op.NativeReceipt, "a1", "source answer"))
				require.NoError(t, src.Emit(b, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt}))
				w.waitCompleted(t, &op, "one", 5*time.Second, "source done")
				p := callResult[proto.SelectionResult](w, "session.selectRoute", map[string]any{"session": h, "routeId": route, "expectedSelectionVersion": version})
				version = p.SelectionVersion
			}
			input := proto.SubmitParams{Session: h, OperationID: "cx-turn", Text: "on cx", RouteID: route, ExpectedSelectionVersion: &version, Intent: "next"}
			if !mixed {
				input.Images = []view.Image{{Data: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aS5sAAAAASUVORK5CYII=", MimeType: "image/png"}}
			}
			w.call("session.submit", input, &op)
			require.That(t, op.State == "accepted", op)
			has := func(role, body string) bool {
				return slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.Role == role && i.Text == body })
			}
			tick := func() {
				w.call("operations.get", proto.OperationRef{OperationID: "cx-turn"}, &op)
				for _, ev := range w.events {
					if strings.Contains(string(ev.Data), "UNATTRIBUTED_STREAM_SENTINEL") || strings.Contains(string(ev.Data), "Historical reference only;") || strings.Contains(string(ev.Data), "PRIVATE_REASONING_SENTINEL") {
						t.Fatal("unsafe native content on WS", ev.Event)
					}
					if unverified && (strings.Contains(string(ev.Data), "UNVERIFIED_INPUT_SENTINEL") || strings.Contains(string(ev.Data), "provisional answer") || strings.Contains(string(ev.Data), "progress output")) {
						t.Fatal("unverified segment leaked native presentation", ev.Event)
					}
				}
				follow(t, w, &snap)
			}
			waitFor(t, 6*time.Second, "first dialog and authenticated segment", func() bool {
				tick()
				return len(snap.Meta.Dialogs) == 1 && snap.Meta.Dialogs[0].Method == "input" && (has("user", "on cx") || unverified && has("history_gap", "handoff_unverified"))
			})
			reads := src.Counts().HistoryReads
			resp := func(v *string, confirm *bool) {
				q := snap.Meta.Dialogs[0]
				w.call("session.dialog", proto.DialogResponse{Session: h, Dialog: q.ID, BindingEpoch: &q.BindingEpoch, Value: v, Confirmed: confirm}, nil)
			}
			value := "continue"
			resp(&value, nil)
			if unverified {
				waitFor(t, 5*time.Second, "command with withheld projection", func() bool { tick(); return len(snap.Meta.Dialogs) == 1 && snap.Meta.Dialogs[0].Method == "confirm" })
				yes := true
				resp(nil, &yes)
				waitFor(t, 5*time.Second, "terminal not a readback proof", func() bool { tick(); return op.State == "completed" && has("history_gap", "handoff_unverified") })
				require.That(t, snap.Meta.Model.ID == "" && snap.Meta.Stats.ContextTokens == nil, "unverified segment supplied model/usage")
				return
			}
			waitFor(t, 6*time.Second, "typed patch before native terminal", func() bool {
				tick()
				return has("assistant", "provisional answer") && has("assistant", "ephemeral progress") && has("tool", "progress output") && snap.Meta.Stats.ContextTokens != nil && *snap.Meta.Stats.ContextTokens == 321 && snap.Meta.Stats.ContextWindow == 8192 && snap.Meta.Model.ID == "codex-fixture-mini" && len(snap.Meta.Dialogs) == 1 && snap.Meta.Dialogs[0].Method == "confirm"
			})
			if op.State != "accepted" || src.Counts().HistoryReads != reads {
				t.Fatal("stream required terminal or reread sealed source", op, reads, src.Counts())
			}
			checkContext := func(stats view.Stats) {
				t.Helper()
				if stats.ContextTokens == nil || *stats.ContextTokens != 321 || stats.ContextWindow != 8192 || stats.ContextPercent == nil || *stats.ContextPercent != 32100.0/8192 {
					t.Fatal("missing or inconsistent Codex context", stats)
				}
			}
			checkContext(snap.Meta.Stats)
			work := snap.Meta.Working
			if !work.Active || !work.Present || work.Turn != 1 || work.Started.IsZero() || work.Input != 298 || work.Output != 23 {
				t.Fatal("missing live native usage", work)
			}
			var userID string
			for _, it := range snap.Items {
				if it.Role == "user" && it.Text == input.Text {
					require.That(t, userID == "" && (mixed || reflect.DeepEqual(it.Images, input.Images)), "duplicate user message or lost live attachment")
					userID = it.ID
				}
			}
			var liveID string
			for _, it := range snap.Items {
				if it.Role == "tool" && it.Text == "progress output" {
					liveID = it.ID
					if it.ToolName != "bash" || !it.Running || !strings.Contains(string(it.Arguments), "fixture action") || mixed && (it.Source != "cx" || it.SegmentID == "") {
						t.Fatal(it)
					}
				}
			}
			yes := true
			resp(nil, &yes)
			waitFor(t, 6*time.Second, "settled native rich projection", func() bool {
				tick()
				return op.State == "completed" && has("tool", "fixture output") && slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.Role == "thinking" && i.Thinking == "visible summary" }) && has("assistant", "fixture answer")
			})
			require.That(t, !has("assistant", "ephemeral progress"), "unpersisted progress became settled history")
			if !slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.ID == liveID && i.HasResult && !i.Running }) {
				t.Fatal("native tool identity changed on settlement")
			}
			if !mixed && !slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.Role == "user" && reflect.DeepEqual(i.Images, input.Images) }) {
				t.Fatal("missing native attachment")
			}
			if !slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.Role == "user" && i.ID == userID && i.Text == input.Text }) {
				t.Fatal("user item changed identity")
			}
			if settled := snap.Meta.Working; settled.Active || !settled.Ended.After(work.Started) || settled.Output != work.Output {
				t.Fatal("missing settled metrics", settled)
			}
			checkContext(snap.Meta.Stats)
			final := snap.Items
			writers := func() [3]int {
				var n [3]int
				b, err := os.ReadFile(filepath.Join(cx, "fixture-counts.jsonl"))
				require.NoError(t, err)
				for i, action := range []string{"create", "thread/resume", "turn/start"} {
					n[i] = strings.Count(string(b), `"action": "`+action+`"`)
				}
				return n
			}
			before := writers()
			require.That(t, before[0] == 1 && before[2] == 1, "unexpected native writer counts", before)
			if fresh := w.snapshot(h); stringify(final) != stringify(fresh.Items) {
				t.Fatalf("patch replay differs from fresh subscription: %s / %s", stringify(final), stringify(fresh.Items))
			}
			stop()
			f, _ = legacyRecoveryDaemon(t, cfg)
			w = recoveryPeer(t, f)
			w.call("session.open", map[string]string{"logicalId": id}, &o)
			cold := w.snapshot(o.Session.Session)
			checkContext(cold.Meta.Stats)
			require.That(t, writers() == before, "cold open launched a writer or dispatched")
			if stringify(cold.Items) != stringify(final) {
				t.Fatalf("cold items differ: %s / %s", stringify(cold.Items), stringify(final))
			}
		})
	}
}

// A fresh Web subscription used to stop at row 256 until turn/completed,
// even though token usage kept advancing and the steer was accepted.
func TestCodexLiveSteerAfterLongOutput(t *testing.T) {
	e := queueEdgeFixture(t)
	const count = 1100
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"holdTurn": true, "liveProgress": count})
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{RouteID: e.cx, CreationID: "create", Cwd: e.root})
	h, v := o.Session.Session, o.Session.SelectionVersion
	snap := e.w.snapshot(h)
	e.submit(h, e.cx, "start", "begin", v, "accepted")
	// The usage event follows all the output for the corresponding input.
	progress := func(tokens int) {
		waitFor(t, 8*time.Second, "Codex usage after live output", func() bool {
			e.op("start")
			follow(t, e.w, &snap)
			n := snap.Meta.Stats.ContextTokens
			return n != nil && *n == tokens && snap.Meta.Working.Active
		})
	}
	progress(count)
	op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: h, OperationID: "steer", Intent: "steer", RouteID: e.cx, ExpectedSelectionVersion: &v, Text: "continue"})
	require.That(t, op.State == "accepted", op)
	progress(1)
	other := recoveryPeer(t, e.fixture)
	fresh := callResult[proto.Snapshot](other, proto.MethodSessionSubscribe, proto.SessionRef{Session: h, MaxBytes: 64 << 10, LazyToolDetails: true})
	for name, s := range map[string]proto.Snapshot{"live": snap, "refreshed": fresh} {
		n := len(s.Items)
		require.That(t, n >= 3 && s.Meta.Working.Active)
		if tail := s.Items[n-3:]; tail[0].Text != "progress 1099" || tail[1].Role != "user" || tail[1].Text != "continue" || tail[2].Text != "steer received" {
			t.Errorf("%s missing live output, tail %q / %q / %q", name, tail[0].Text, tail[1].Text, tail[2].Text)
		}
	}
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &snap.Meta.BindingEpoch}, nil)
	final := e.w.until(h, 8*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Working.Active && len(s.Items) == count+4 && s.Items[count+3].Text == "interrupted"
	})
	require.That(t, final.Items[0].Text == "begin" && final.Items[count+1].Text == "continue" && final.Items[count+2].Text == "steer received")
	for i := range count {
		require.Thatf(t, final.Items[1+i].Text == "progress "+strconv.Itoa(i), "lost native progress %d", i)
	}
	require.That(t, e.cxCount(t, "turn/start") == 1 && e.cxCount(t, "turn/steer") == 1)
}
