package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestRouteLiveStopTurn(t *testing.T) {
	for _, timing := range []string{"aborted", "before ACK"} {
		t.Run(timing, func(t *testing.T) {
			h := liveDisplayHandle(t)
			w := h.routes.writer
			accept := func() {
				h.routes.sending = nil
				h.routes.turns = map[string][]catalog.Operation{"": {{ID: "one"}}}
				h.replayDisplay()
				h.publish()
			}
			if timing == "aborted" {
				accept()
			}
			h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.TurnStarted, State: &driver.StateUpdate{}})
			frame := &driver.LiveFrame{MessageCount: 1, Items: []view.Item{
				{ID: "partial", Role: "assistant", Text: "unfinished", MessageIndex: 1, Running: true},
				{ID: "tool:w", Role: "tool", ToolID: "w", ToolName: "write", Arguments: []byte(`{"path":"abc"}`), Running: true},
				{ID: "tool:done", Role: "tool", ToolID: "done", HasResult: true, Error: true},
			}}
			h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.MessageUpdated, TurnID: "display", Live: frame})
			old := h.captureSnapshot()
			end := driver.Event{Source: w.Source(), Kind: driver.TurnEnded, Outcome: driver.TurnCompleted, State: &driver.StateUpdate{
				Queue: &driver.QueueSnapshot{FollowUp: []string{"next"}}, Working: &view.Working{Present: true, Output: 7},
			}}
			if timing == "aborted" {
				end.Outcome = driver.TurnInterrupted
			}
			h.displayUpdate(w, end)
			h.finishDisplay(end)
			if timing == "before ACK" {
				require.That(t, len(h.snapshot.Items) == 0, "published before ACK")
				h.routes.earlyEnd = map[string]bool{"": true}
				h.routes.unkeyedStarted = false
				accept()
			} else {
				require.That(t, len(old.Items) == 3 && old.Items[0].Running && old.Items[1].Running, "changed captured snapshot")
			}
			require.That(t, frame.Items[0].Running && frame.Items[1].Running, "changed driver frame")
			items, m := h.snapshot.Items, h.snapshot.Meta
			require.That(t, len(items) == 3 && !items[0].Running && items[0].Text == "unfinished", items)
			require.That(t, !items[1].Running && !items[1].HasResult && string(items[1].Arguments) == `{"path":"abc"}`, items[1])
			require.That(t, items[2].HasResult && items[2].Error && m.Working.Output == 7 && len(m.FollowUp) == 1 && m.FollowUp[0] == "next", m)
		})
	}
}

type liveStopDriver struct{ *streamBenchDriver }

func (liveStopDriver) ExecutionPolicy() driver.ExecutionPolicy {
	return driver.ExecutionPolicy{EOF: driver.FencedReleaseOnEOF, FenceCleanupFailure: true, ParkGracefulClose: true}
}

func TestRouteLiveStopBinding(t *testing.T) {
	for _, reason := range []string{"error", "exited", "EOF", "released", "old epoch"} {
		t.Run(reason, func(t *testing.T) {
			d := &streamBenchDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi", Namespace: "test"})}
			reg, err := driver.NewRegistry(driver.Instance{ID: "worker", Kind: "pi", Driver: liveStopDriver{d}, Health: driver.Ready})
			require.NoError(t, err)
			h := newHandle(&Server{ctx: t.Context(), backends: reg}, "", t.TempDir())
			w, err := h.routes.controller.Open(t.Context(), reg, "worker", driver.OpenRequest{Epoch: 1, CWD: h.state.Cwd})
			require.NoError(t, err)
			t.Cleanup(func() {
				close(h.done)
				_ = w.Close()
				h.ops.Wait()
			})
			h.routes.writer, h.routes.epoch, h.phase = w, 1, proto.PhaseLive
			h.watchRoute(w)
			(<-h.jobs)() // IdentityReady
			state := driver.StateUpdate{
				Compacting: new(true), Working: &view.Working{Active: true, Present: true, Output: 11}, Stats: &view.Stats{Output: 23},
				Queue: &driver.QueueSnapshot{Steering: []string{"queued"}, FollowUp: []string{"next"}},
			}
			frame := &driver.LiveFrame{MessageCount: 1, Items: []view.Item{{ID: "partial", Text: "body", Running: true}}}
			h.routes.live = routeLive{frame: frame, state: state}
			h.replaceLiveTail(true)
			h.routes.live.pausePreview = true
			pending := liveProjection{routeLive: h.routes.live, owner: liveCorrelated}
			h.routes.stream.live = &pending
			old := h.captureSnapshot()
			switch reason {
			case "error":
				require.NoError(t, d.Emit(d.binding, driver.Event{Kind: driver.BindingError}))
			case "exited":
				require.NoError(t, d.Emit(d.binding, driver.Event{Kind: driver.BindingExited}))
			case "EOF":
				require.NoError(t, w.Close())
			case "old epoch":
				h.routes.epoch++
				require.NoError(t, w.Close())
			case "released":
				// An event already in the mailbox must not interrupt a controlled release.
				require.NoError(t, d.Emit(d.binding, driver.Event{Kind: driver.BindingError}))
				late := nextCodexPost(t, h)
				h.releaseClosedRoute(nil)
				late()
				require.That(t, !h.routes.paused && h.snapshot.Items[0].Running, "late event interrupted release")
			}
			(<-h.jobs)()
			for h.routes.releasing(w) {
				(<-h.jobs)()
			}
			if reason == "old epoch" {
				require.That(t, h.snapshot.Revision == old.Revision && h.snapshot.Items[0].Running, "old exit changed display")
				return
			}
			m, items := h.snapshot.Meta, h.snapshot.Items
			require.That(t, !m.Working.Active && !m.Compacting && !h.routes.live.pausePreview && len(m.Steering)+len(m.FollowUp) == 0, m)
			require.That(t, m.Working.Output == 11 && m.Stats.Output == 23 && len(items) == 1 && !items[0].Running && items[0].Text == "body", items)
			require.That(t, !pending.frame.Items[0].Running && !pending.pausePreview && !pending.state.Working.Active, "pending frame still active")
			require.That(t, old.Items[0].Running && old.Meta.Working.Active && old.Meta.Compacting && len(old.Meta.Steering) == 1, old)
			require.That(t, frame.Items[0].Running && state.Working.Active && *state.Compacting && len(state.Queue.Steering) == 1, "mutated driver inputs")
		})
	}
}
