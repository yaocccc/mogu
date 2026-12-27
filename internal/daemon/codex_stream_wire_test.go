//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func codexStreamSource() *captureRouteFake {
	return &captureRouteFake{drivertest.New(drivertest.Config{Namespace: "source", PublicHistory: []string{"source question", "source answer"}, Models: []driver.Model{{Provider: "p", ID: "A"}}}), make(chan driver.Binding, 2)}
}

// The native peer withholds assistant/tool deltas from thread/read until the
// client answers its second request. A terminal-only implementation cannot pass.
func TestMultiBackendCodexStreamWire(t *testing.T) {
	for _, mode := range []string{"single", "handoff"} {
		t.Run(mode, func(t *testing.T) {
			handoff := mode == "handoff"
			cfg, cx, d := codexStreamConfig(t, "../../tests/fake_codex_app_server.py")
			value := "continue"
			if handoff {
				value = "two"
			}
			writeJSON(t, filepath.Join(cx, "fixture.json"), map[string]any{
				"requests": []string{"input", "command"}, "streamWhilePending": true,
				"choiceOptions": true, "isOther": true, "expectedInput": value,
			})
			src := codexStreamSource()
			instances := []driver.Instance{{ID: "cx", Kind: "codex", Driver: d, Health: driver.Ready, Capabilities: driver.Capabilities{Images: true}}}
			if handoff {
				instances = append(instances, driver.Instance{ID: "source", Kind: "fake", Driver: src, Health: driver.Ready})
			}
			reg, e := driver.NewRegistry(instances...)
			require.NoError(t, e)
			cfg.Backends = reg
			f, stop := recoveryDaemon(t, cfg)
			w := recoveryPeer(t, f)
			preview := callResult[proto.ModelsPreviewResult](w, "models.preview", map[string]string{"cwd": cfg.Cwd})
			from := routeIDFor(preview, "source", "")
			route := routeIDFor(preview, "cx", "codex-fixture")
			require.That(t, route != "" && (!handoff || from != ""), preview)
			first := route
			if handoff {
				first = from
			}
			o := callResult[proto.SessionOpened](w, "session.new", map[string]string{"cwd": cfg.Cwd, "routeId": first})
			h := o.Session.Session
			snap := w.snapshot(h)
			id := snap.Meta.LogicalID
			var op proto.OperationStatus
			var source *wire
			var sourceSession string
			promptText := "on cx"
			if handoff {
				w.call("session.submit", proto.SubmitParams{Session: h, OperationID: "one", Text: "source question", RouteID: from}, &op)
				b := <-src.opened
				require.NoError(t, src.AppendAssistant(b.Source().Key, op.NativeReceipt, "a1", "source answer"))
				require.NoError(t, src.Emit(b, driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt, Outcome: driver.TurnCompleted}))
				w.waitCompleted(t, &op, "one", 5*time.Second, "source done")
				draft := callResult[proto.SessionHandoffResult](w, proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: h, TargetBackend: "cx"})
				promptText = draft.Text + "on cx"
				// follow consumes patches from a single subscription. Keep the
				// source reader attached separately to check approval isolation.
				source, sourceSession = w, h
				w = recoveryPeer(t, f)
				o = callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{Cwd: draft.Cwd, RouteID: route})
				h = o.Session.Session
				snap = w.snapshot(h)
				id = snap.Meta.LogicalID
			}
			input := proto.SubmitParams{Session: h, OperationID: "cx-turn", Text: promptText, RouteID: route}
			if !handoff {
				input.Images = []view.Image{{Data: journeyPNG, MimeType: "image/png"}}
			}
			w.call("session.submit", input, &op)
			require.That(t, op.State == "accepted", op)
			if handoff {
				require.That(t, op.LogicalID == id && len(source.snapshot(sourceSession).Meta.Dialogs) == 0, op)
				snap = w.snapshot(h)
				require.That(t, snap.Meta.Source == "cx" && len(source.snapshot(sourceSession).Meta.Dialogs) == 0, snap.Meta)
			}
			userInput := func(text string) bool {
				if !handoff {
					return text == input.Text
				}
				return strings.HasPrefix(text, "# Conversation Handoff") && strings.Contains(text, "source question") && strings.Contains(text, "source answer") && strings.HasSuffix(text, "on cx")
			}
			has := func(role, body string) bool {
				return slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.Role == role && i.Text == body })
			}
			tick := func() {
				w.call("operations.get", proto.OperationRef{OperationID: "cx-turn"}, &op)
				for _, ev := range w.events {
					data := string(ev.Data)
					require.That(t, !strings.Contains(data, "UNATTRIBUTED_STREAM_SENTINEL") && !strings.Contains(data, "Historical reference only;") &&
						!strings.Contains(data, "PRIVATE_REASONING_SENTINEL"), "unsafe native content on WS", ev.Event)
				}
				follow(t, w, &snap)
			}
			waitFor(t, 6*time.Second, "first dialog and native input", func() bool {
				tick()
				return len(snap.Meta.Dialogs) == 1 && snap.Meta.Dialogs[0].Method == "select" && snap.Meta.Dialogs[0].Questionnaire != nil && slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.Role == "user" && userInput(i.Text) })
			})
			requireSubmitBusy(w, proto.SubmitParams{Session: h, RouteID: route, OperationID: "during-dialog", Text: "not an answer"})
			reads := src.Counts().HistoryReads
			resp := func(v *string, confirm *bool) {
				q := snap.Meta.Dialogs[0]
				w.call("session.dialog", proto.DialogResponse{Session: h, Dialog: q.ID, BindingEpoch: &q.BindingEpoch, Value: v, Confirmed: confirm}, nil)
			}
			require.That(t, slices.Equal(snap.Meta.Dialogs[0].Questionnaire.Questions[0].Options, []string{"one", "two"}), snap.Meta.Dialogs)
			q0 := snap.Meta.Dialogs[0]
			var ans view.QuestionAnswer
			if slices.Contains(q0.Questionnaire.Questions[0].Options, value) {
				ans.Choices = []string{value}
			} else {
				ans.Custom = []string{value}
			}
			w.call("session.dialog", proto.DialogResponse{Session: h, Dialog: q0.ID, BindingEpoch: &q0.BindingEpoch, Answer: &ans}, nil)
			waitFor(t, 6*time.Second, "typed patch before native terminal", func() bool {
				tick()
				return has("assistant", "provisional answer") && has("assistant", "ephemeral progress") && has("tool", "progress output") && snap.Meta.Stats.ContextTokens != nil && *snap.Meta.Stats.ContextTokens == 321 && snap.Meta.Stats.ContextWindow == 8192 && snap.Meta.Model.ID == "codex-fixture-mini" && len(snap.Meta.Dialogs) == 1 && snap.Meta.Dialogs[0].Method == "confirm"
			})
			if op.State != "accepted" || src.Counts().HistoryReads != reads {
				t.Fatal("stream required terminal or reread source", op, reads, src.Counts())
			}
			checkContext := func(stats view.Stats) {
				t.Helper()
				require.That(t, stats.ContextTokens != nil && *stats.ContextTokens == 321 && stats.ContextWindow == 8192 &&
					stats.ContextPercent != nil && *stats.ContextPercent == 32100.0/8192, "missing or inconsistent Codex context", stats)
			}
			checkContext(snap.Meta.Stats)
			work := snap.Meta.Working
			require.That(t, work.Active && work.Present && work.Turn == 1 && !work.Started.IsZero() && work.Input == 298 && work.Output == 23, "missing live native usage", work)
			var userID string
			for _, it := range snap.Items {
				if it.Role == "user" && userInput(it.Text) {
					require.That(t, userID == "" && it.OperationID == input.OperationID && reflect.DeepEqual(it.Images, input.Images), "duplicate user message or lost live attachment")
					userID = it.ID
				}
			}
			var liveID string
			for _, it := range snap.Items {
				if it.Role == "tool" && it.Text == "progress output" {
					liveID = it.ID
					require.That(t, it.ToolName == "bash" && it.Running && strings.Contains(string(it.Arguments), "fixture action") && snap.Meta.Source == "cx", it)
				}
			}
			yes := true
			resp(nil, &yes)
			waitFor(t, 6*time.Second, "settled native rich projection", func() bool {
				tick()
				return op.State == "completed" && has("tool", "fixture output") && slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.Role == "thinking" && i.Thinking == "visible summary" }) && has("assistant", "fixture answer")
			})
			require.That(t, !has("assistant", "ephemeral progress"), "unpersisted progress became settled history")
			require.That(t, slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.ID == liveID && i.HasResult && !i.Running }), "native tool identity changed on settlement")
			require.That(t, slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.Role == "user" && reflect.DeepEqual(i.Images, input.Images) }), "missing native attachment")
			require.That(t, slices.ContainsFunc(snap.Items, func(i view.Item) bool { return i.Role == "user" && i.ID == userID && userInput(i.Text) }), "user item changed identity")
			settled := snap.Meta.Working
			require.That(t, !settled.Active && settled.Ended.After(work.Started) && settled.Output == work.Output, "missing settled metrics", settled)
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
			f, _ = recoveryDaemon(t, cfg)
			w = recoveryPeer(t, f)
			w.call("session.open", map[string]string{"logicalId": id}, &o)
			cold := w.snapshot(o.Session.Session)
			checkContext(cold.Meta.Stats)
			require.That(t, writers() == before, "cold open launched a writer or dispatched")
			// The writer's echo hint is not part of native history.
			want := slices.Clone(final)
			require.That(t, want[0].ID == userID && want[0].OperationID == input.OperationID, want[0])
			want[0].OperationID = ""
			if stringify(cold.Items) != stringify(want) {
				t.Fatalf("cold items differ: %s / %s", stringify(cold.Items), stringify(want))
			}
		})
	}
}

func (e edgeFixture) codexStreamDraft() string {
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{RouteID: e.cx, Cwd: e.root})
	return o.Session.Session
}

// The usage event follows all the output for the corresponding input.
func (e edgeFixture) waitCodexProgress(t *testing.T, snap *proto.Snapshot, tokens int) {
	t.Helper()
	waitFor(t, 8*time.Second, "Codex usage after live output", func() bool {
		e.op("start")
		follow(t, e.w, snap)
		n := snap.Meta.Stats.ContextTokens
		return n != nil && *n == tokens && snap.Meta.Working.Active
	})
}

const codexProgressCount = 1100

func (e edgeFixture) finishCodexSteer(t *testing.T, h string, snap proto.Snapshot, count int) {
	t.Helper()
	e.waitCodexProgress(t, &snap, 1)
	fresh := callResult[proto.Snapshot](recoveryPeer(t, e.fixture), proto.MethodSessionSubscribe, proto.SessionRef{Session: h, MaxBytes: 64 << 10, LazyToolDetails: true})
	for name, s := range map[string]proto.Snapshot{"live": snap, "refreshed": fresh} {
		n := len(s.Items)
		require.That(t, s.Meta.Working.Active && n >= 3, "missing live tail", name, n)
		tail := s.Items[n-3:]
		require.That(t, tail[0].Text == "progress "+strconv.Itoa(count-1) && tail[1].Role == "user" && tail[1].OperationID == "steer" && tail[1].Text == "continue" && tail[2].Text == "steer received", name, tail)
	}
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &snap.Meta.BindingEpoch}, nil)
	var final proto.Snapshot
	e.w.until(h, 8*time.Second, func(s proto.Snapshot) bool {
		if s.Meta.Working.Active || len(s.Items) == 0 || s.ItemBase+len(s.Items) != count+4 || s.Items[len(s.Items)-1].Text != "interrupted" {
			return false
		}
		for s.ItemBase > 0 {
			var page proto.SessionHistoryPage
			q := proto.SessionHistoryParams{Session: h, Revision: s.Revision, Before: s.ItemBase, MaxBytes: 256 << 10}
			if err := e.w.wait(e.w.send(proto.MethodSessionHistory, q), &page); err != nil {
				require.That(t, err.Code == proto.CodeConflict, err)
				return false // retry the entire read at the new revision
			}
			require.That(t, page.Revision == s.Revision && len(page.Items) > 0 && page.ItemBase+len(page.Items) == s.ItemBase, "non-adjacent history")
			s.Items, s.ItemBase = append(page.Items, s.Items...), page.ItemBase
		}
		final = s
		return true
	})
	require.That(t, final.Items[0].OperationID == "start" && final.Items[count+1].OperationID == "steer")
	require.That(t, final.Items[0].Text == "begin" && final.Items[count+1].Text == "continue" && final.Items[count+2].Text == "steer received")
	for i := range count {
		require.Thatf(t, final.Items[1+i].Text == "progress "+strconv.Itoa(i), "lost native progress %d", i)
	}
	require.That(t, e.cxCount(t, "turn/start") == 1 && e.cxCount(t, "turn/steer") == 1 && e.cxCount(t, "turn/interrupt") == 1)
}

// A fresh Web subscription used to stop at row 256 until turn/completed,
// even though token usage kept advancing and the steer was accepted.
func TestCodexLiveSteerAfterLongOutput(t *testing.T) {
	e := queueEdgeFixture(t)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"holdTurn": true, "liveProgress": codexProgressCount})
	h := e.codexStreamDraft()
	snap := e.w.snapshot(h)
	e.submit(h, e.cx, "start", "begin", "accepted")
	e.waitCodexProgress(t, &snap, codexProgressCount)
	op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: h, OperationID: "steer", RouteID: e.cx, Text: "continue"})
	require.That(t, op.State == "accepted", op)
	e.finishCodexSteer(t, h, snap, codexProgressCount)
}

func TestCodexBurstBeforeReceipt(t *testing.T) {
	// Each burst is larger than both the binding outbox and controller queue.
	const count = 100
	t.Run("start", func(t *testing.T) {
		e := queueEdgeFixture(t)
		writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"liveProgress": count, "liveBurst": "normal", "startAckAfterEnd": "matching"})
		h := e.codexStreamDraft()
		op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: h, OperationID: "start", RouteID: e.cx, Text: "begin"})
		// The actor may already have settled the turn by the time it replies.
		require.That(t, op.RouteID == e.cx && op.NativeReceipt != "" && (op.State == "accepted" || op.State == "completed"), op)
		final := e.await(t, "start", "completed")
		require.That(t, final.NativeReceipt == op.NativeReceipt, final)
		e.w.until(h, 5*time.Second, func(s proto.Snapshot) bool {
			return !s.Meta.Working.Active && len(s.Items) > 0 && s.ItemBase+len(s.Items) == count+2 && s.Items[len(s.Items)-1].Text == "fixture answer"
		})
		require.That(t, e.cxCount(t, "turn/start") == 1)
	})
	t.Run("steer and interrupt", func(t *testing.T) {
		e := queueEdgeFixture(t)
		writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"holdTurn": true, "preAckProgress": count})
		h := e.codexStreamDraft()
		e.submit(h, e.cx, "start", "begin", "accepted")
		op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: h, OperationID: "steer", RouteID: e.cx, Text: "continue"})
		require.That(t, op.State == "accepted", op)
		snap := e.w.snapshot(h)
		// Drop the subscription before interrupting: the unpaced burst would
		// otherwise overflow this slow reader's patch queue. The test checks
		// writer receipts and events, not slow-reader behavior.
		e.w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: h}, nil)
		e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &snap.Meta.BindingEpoch}, nil)
		// The interrupted turn settles its ordered operations as failed.
		e.await(t, "steer", "failed")
		e.w.until(h, 5*time.Second, func(s proto.Snapshot) bool {
			return !s.Meta.Working.Active && len(s.Items) > 0 && s.ItemBase+len(s.Items) == 2*count+3 && s.Items[len(s.Items)-1].Text == "interrupted"
		})
		require.That(t, e.cxCount(t, "turn/steer") == 1 && e.cxCount(t, "turn/interrupt") == 1)
	})
	t.Run("compact", func(t *testing.T) {
		e := queueEdgeFixture(t)
		m := discoveredCodex(t, e)
		e.submitCompleted(t, m.Session, e.cx, "resume", "resume live")
		live := e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
			return s.Meta.Phase == proto.PhaseLive && !s.Meta.Busy && s.Meta.Actions.Compact
		})
		base := live.ItemBase + len(live.Items)
		writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"completeBeforeCompactAck": true, "preAckProgress": count})
		e.w.call(proto.MethodSessionCompact, proto.CompactParams{Session: m.Session}, nil)
		e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
			return !s.Meta.Compacting && len(s.Items) > 0 && s.ItemBase+len(s.Items) == base+count+1 && s.Items[len(s.Items)-1].Role == "compaction"
		})
		require.That(t, e.cxCount(t, "thread/compact/start") == 1)
	})
}

func TestCodexBurst(t *testing.T) {
	for _, mode := range []string{"normal", "gated"} {
		t.Run(mode, func(t *testing.T) {
			e := queueEdgeFixture(t)
			// Exercise 4400 unpaced native events with the reader active.
			// The gated case deliberately blocks draining: stay within the
			// RPC client's 4096-event limit while overflowing the actor queue.
			count := 2 * codexProgressCount
			if mode == "gated" {
				count = codexProgressCount
			}
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"holdTurn": true, "liveProgress": count, "liveBurst": "gated"})
			var hold atomic.Bool
			blocked, release := make(chan struct{}), make(chan struct{})
			if mode == "gated" {
				daemon.InstallCrashBarrier(e.s, func(stage string) {
					if stage == "registered" && hold.Swap(false) {
						close(blocked)
						<-release
					}
				})
			}
			h := e.codexStreamDraft()
			e.submit(h, e.cx, "start", "begin", "accepted")
			// A start ACK can precede its user row. Without that prefix at
			// steer dispatch, live operation hints must wait for history.
			e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
				return len(s.Items) == 1 && s.Items[0].OperationID == "start"
			})
			e.w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: h}, nil)
			releaseBurst := func() {
				require.NoError(t, os.WriteFile(filepath.Join(e.cxHome, "release-burst"), nil, 0600))
			}
			if mode == "normal" {
				releaseBurst()
			}
			hold.Store(true)
			id := e.w.send(proto.MethodSessionSubmit, proto.SubmitParams{Session: h, OperationID: "steer", RouteID: e.cx, Text: "continue"})
			if mode == "gated" {
				// Stall the actor in steer admission for the entire burst.
				func() {
					defer close(release)
					select {
					case <-blocked:
					case <-time.After(3 * time.Second):
						t.Fatal("actor did not enter registration")
					}
					releaseBurst()
					waitFor(t, 3*time.Second, "native burst while actor blocked", func() bool { return e.cxCount(t, "burst/finished") == 1 })
				}()
			}
			var op proto.OperationStatus
			e.w.mustWait(id, &op)
			require.That(t, op.State == "accepted", op)
			// Resubscribe after the burst to isolate the writer from the peer's
			// separate patch queue. The turn is still held open.
			e.finishCodexSteer(t, h, e.w.snapshot(h), count)
		})
	}
}
