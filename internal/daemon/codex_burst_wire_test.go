//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestCodexBurstBeforeReceipt(t *testing.T) {
	// Each burst is larger than both the binding outbox and controller queue.
	const count = 100
	t.Run("start", func(t *testing.T) {
		e := queueEdgeFixture(t)
		writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"liveProgress": count, "liveBurst": "normal", "startAckAfterEnd": "matching"})
		o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{RouteID: e.cx, CreationID: "create", Cwd: e.root})
		h, v := o.Session.Session, o.Session.SelectionVersion
		op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: h, OperationID: "start", Intent: "next", RouteID: e.cx, ExpectedSelectionVersion: &v, Text: "begin"})
		// The actor may already have settled the turn by the time it replies.
		require.That(t, op.RouteID == e.cx && op.NativeReceipt != "" && (op.State == "accepted" || op.State == "completed"), op)
		final := e.await(t, "start", "completed")
		require.That(t, final.NativeReceipt == op.NativeReceipt, final)
		e.w.until(h, 5*time.Second, func(s proto.Snapshot) bool {
			return !s.Meta.Working.Active && len(s.Items) == count+2 && s.Items[count+1].Text == "fixture answer"
		})
		require.That(t, e.cxCount(t, "turn/start") == 1)
	})
	t.Run("steer and interrupt", func(t *testing.T) {
		e := queueEdgeFixture(t)
		writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"holdTurn": true, "preAckProgress": count})
		o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{RouteID: e.cx, CreationID: "create", Cwd: e.root})
		h, v := o.Session.Session, o.Session.SelectionVersion
		e.submit(h, e.cx, "start", "begin", v, "accepted")
		op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: h, OperationID: "steer", Intent: "steer", RouteID: e.cx, ExpectedSelectionVersion: &v, Text: "continue"})
		require.That(t, op.State == "accepted", op)
		snap := e.w.snapshot(h)
		e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &snap.Meta.BindingEpoch}, nil)
		e.w.until(h, 5*time.Second, func(s proto.Snapshot) bool {
			return !s.Meta.Working.Active && len(s.Items) == 2*count+3 && s.Items[2*count+2].Text == "interrupted"
		})
		require.That(t, e.cxCount(t, "turn/steer") == 1 && e.cxCount(t, "turn/interrupt") == 1)
	})
	t.Run("compact", func(t *testing.T) {
		e := queueEdgeFixture(t)
		m := discoveredCodex(t, e)
		writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"completeBeforeCompactAck": true, "preAckProgress": count})
		e.w.call(proto.MethodSessionCompact, proto.CompactParams{Session: m.Session}, nil)
		e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
			return !s.Meta.Compacting && len(s.Items) == count+2 && s.Items[count+1].Role == "compaction"
		})
		require.That(t, e.cxCount(t, "thread/compact/start") == 1)
	})
}

func TestCodexBurst(t *testing.T) {
	for _, mode := range []string{"normal", "gated"} {
		t.Run(mode, func(t *testing.T) {
			e := queueEdgeFixture(t)
			// Each message produces both a start and a completion, without pacing.
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"holdTurn": true, "liveProgress": 1100, "liveBurst": mode})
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
			o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{RouteID: e.cx, CreationID: "create", Cwd: e.root})
			h, v := o.Session.Session, o.Session.SelectionVersion
			e.submit(h, e.cx, "start", "begin", v, "accepted")
			hold.Store(true)
			id := e.w.send(proto.MethodSessionSubmit, proto.SubmitParams{Session: h, OperationID: "steer", Intent: "steer", RouteID: e.cx, ExpectedSelectionVersion: &v, Text: "continue"})
			if mode == "gated" {
				// Stall the actor in steer admission for the entire burst.
				func() {
					defer close(release)
					select {
					case <-blocked:
					case <-time.After(3 * time.Second):
						t.Fatal("actor did not enter registration")
					}
					require.NoError(t, os.WriteFile(filepath.Join(e.cxHome, "release-burst"), nil, 0600))
					waitFor(t, 3*time.Second, "native burst while actor blocked", func() bool { return e.cxCount(t, "burst/finished") == 1 })
				}()
			}
			var op proto.OperationStatus
			e.w.mustWait(id, &op)
			require.That(t, op.State == "accepted", op)
			// Subscribe after the burst to isolate the writer from the peer's
			// separate patch queue. The turn is still held open.
			snap := e.w.snapshot(h)
			waitFor(t, 8*time.Second, "usage after steer", func() bool {
				e.op("start")
				follow(t, e.w, &snap)
				n := snap.Meta.Stats.ContextTokens
				return n != nil && *n == 1 && snap.Meta.Working.Active
			})
			fresh := callResult[proto.Snapshot](recoveryPeer(t, e.fixture), proto.MethodSessionSubscribe, proto.SessionRef{Session: h, MaxBytes: 64 << 10, LazyToolDetails: true})
			for _, s := range []proto.Snapshot{snap, fresh} {
				n := len(s.Items)
				require.That(t, s.Meta.Working.Active && n >= 3, "missing live tail", n)
				tail := s.Items[n-3:]
				require.That(t, tail[0].Text == "progress 1099" && tail[1].Role == "user" && tail[1].Text == "continue" && tail[2].Text == "steer received", tail)
			}
			e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &snap.Meta.BindingEpoch}, nil)
			e.w.until(h, 8*time.Second, func(s proto.Snapshot) bool {
				return !s.Meta.Working.Active && len(s.Items) == 1104 && s.Items[1103].Text == "interrupted"
			})
			require.That(t, e.cxCount(t, "turn/start") == 1 && e.cxCount(t, "turn/steer") == 1 && e.cxCount(t, "turn/interrupt") == 1)
		})
	}
}
