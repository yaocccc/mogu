package daemon

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func liveDisplayHandle(t *testing.T) *handle {
	t.Helper()
	d := &executionFake{
		Fake:   drivertest.New(drivertest.Config{Kind: "pi", Namespace: "test"}),
		policy: driver.ExecutionPolicy{UnkeyedTurns: true},
	}
	reg, err := driver.NewRegistry(driver.Instance{ID: "worker", Kind: "pi", Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	h := &handle{s: &Server{backends: reg}}
	w, err := h.routes.controller.Open(t.Context(), reg, "worker", driver.OpenRequest{Epoch: 1, CWD: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	h.routes.writer, h.routes.epoch, h.routes.sending = w, 1, &routeInput{}
	h.routes.unkeyedStarted = true
	return h
}

func TestRouteLiveAcceptanceAndHistory(t *testing.T) {
	t.Parallel()
	h := liveDisplayHandle(t)
	w := h.routes.writer
	h.state.Items = []view.Item{{ID: "stable", Role: "assistant", MessageIndex: 3}}
	h.state.MessageCount, h.routes.stableN = 3, 1
	h.publish()
	frame := &driver.LiveFrame{MessageCount: 2, Title: strings.Repeat("文", 101), Items: []view.Item{
		{ID: "live-1/0", Role: "user", MessageIndex: 1, Text: "clipped"},
		{ID: "live-2/0", Role: "assistant", MessageIndex: 2, Text: "A"},
	}}
	e := driver.Event{Source: w.Source(), Kind: driver.MessageUpdated, TurnID: "display", Live: frame,
		Display: &driver.DisplayUpdate{}, ItemID: "old", Text: "legacy", State: &driver.StateUpdate{Working: &view.Working{Active: true, Output: 3}}}
	h.displayUpdate(w, e)
	require.That(t, len(h.snapshot.Items) == 1 && !h.snapshot.Meta.Working.Active, h.snapshot)
	h.routes.sending = nil
	h.trackAccepted(catalog.Operation{ID: "one"}, "")
	h.publish()
	old := h.snapshot
	require.That(t, len(old.Items) == 3 && old.Items[2].Text == "A" && old.Items[2].MessageIndex == 5 && old.Meta.Working.Output == 3, old)
	require.That(t, old.Meta.MessageCount == 5 && old.Meta.Title == strings.Repeat("文", 99)+"…" && h.state.MessageCount == 3, old.Meta)
	rev := old.Revision
	h.displayUpdate(w, e)
	require.That(t, h.snapshot.Revision == rev && frame.Items[1].MessageIndex == 2, h.snapshot)
	e.Live = &driver.LiveFrame{MessageCount: 2, Title: frame.Title, Items: []view.Item{frame.Items[0], {ID: "tool:x", Role: "tool", MessageIndex: 2}, frame.Items[1]}}
	e.State = &driver.StateUpdate{Working: &view.Working{Active: true, Output: 4}}
	h.displayUpdate(w, e)
	require.That(t, h.snapshot.Revision == rev+1 && h.snapshot.Meta.Working.Output == 4 && h.snapshot.Items[2].ID == "tool:x" && old.Items[2].Text == "A", h.snapshot)
	h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.TurnEnded})
	h.routes.unkeyedStarted = false
	h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.HistoryStable, TurnID: "display", ItemID: "answer"})
	h.applyRouteHistory(session.ProjectedSpan{History: driver.History{Through: "answer"}, MessageCount: 2, Items: []view.Item{{ID: "answer", MessageIndex: 2}}}, true)
	require.That(t, h.routes.stableN == 2 && len(h.snapshot.Items) == 2 && h.snapshot.Items[1].MessageIndex == 5 && h.snapshot.Meta.MessageCount == 5, h.snapshot)
}

func TestRouteLiveFastEndAndPatch(t *testing.T) {
	t.Parallel()
	h := liveDisplayHandle(t)
	w := h.routes.writer
	src := w.Source()
	ev := driver.Event{Source: src, Kind: driver.MessageUpdated, TurnID: "first",
		Live: &driver.LiveFrame{MessageCount: 1, Items: []view.Item{{ID: "first/0", MessageIndex: 1}}}}
	h.displayUpdate(w, ev)
	h.finishDisplay(driver.Event{Source: src, Kind: driver.TurnEnded})
	h.routes.unkeyedStarted = false
	h.routes.earlyEnd = map[string]driver.TurnOutcome{"": driver.TurnCompleted}
	h.routes.sending = nil
	h.routes.turns = map[string][]catalog.Operation{"": {{ID: "fast"}}}
	h.replayDisplay()
	h.publish()
	require.That(t, len(h.snapshot.Items) == 1 && h.snapshot.Items[0].ID == "first/0", h.snapshot)
	h.finishDisplay(driver.Event{Source: src, Kind: driver.HistoryStable, TurnID: "first", ItemID: "saved"})
	h.routes.earlyEnd = nil
	h.routes.unkeyedStarted = true
	h.displayUpdate(w, driver.Event{Source: src, Kind: driver.TurnStarted, State: &driver.StateUpdate{Working: &view.Working{Active: true}}})
	ev.TurnID = "second"
	a := view.Item{ID: "a", Role: "assistant", Text: "A", MessageIndex: 1}
	b := view.Item{ID: "b", Role: "assistant", Text: "B", MessageIndex: 1}
	ev.Live = &driver.LiveFrame{MessageCount: 1, Items: []view.Item{a, b}}
	h.displayUpdate(w, ev)
	h.applyRouteHistory(session.ProjectedSpan{History: driver.History{Through: "saved"}, MessageCount: 1, Items: []view.Item{{ID: "saved", MessageIndex: 1}}}, true)
	held := h.snapshot
	require.That(t, len(held.Items) == 3 && held.Items[1].MessageIndex == 2 && held.Meta.MessageCount == 2, held)
	ev.Live = &driver.LiveFrame{MessageCount: 1, Items: []view.Item{a}}
	h.displayUpdate(w, ev)
	b.Text = "corrected"
	ev.Live = &driver.LiveFrame{MessageCount: 1, Items: []view.Item{a, b}}
	h.displayUpdate(w, ev)
	require.That(t, held.Items[2].Text == "B", "append after shrink changed a retained snapshot")
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 2)}
	client := h.subscribeTestPeer(p, proto.SessionRef{})
	b.Text += "!"
	ev.Live = &driver.LiveFrame{MessageCount: 1, Items: []view.Item{a, b}}
	ev.State = &driver.StateUpdate{Working: &view.Working{Active: true, Output: 5}}
	h.displayUpdate(w, ev)
	require.That(t, len(p.out) == 1, "working and text should share a patch")
	patch := receiveWindowPatch(t, p)
	require.NoError(t, client.Apply(patch))
	require.That(t, patch.Items == nil && len(patch.Deltas) == 1 && patch.Deltas[0].Text == "!" && client.Meta.Working.Output == 5, patch)
}

func TestRouteLiveFailurePreview(t *testing.T) {
	t.Parallel()
	h := liveDisplayHandle(t)
	w := h.routes.writer
	e := driver.Event{Source: w.Source(), Kind: driver.MessageUpdated, TurnID: "display",
		Live: &driver.LiveFrame{}, Display: &driver.DisplayUpdate{Failed: true}, State: &driver.StateUpdate{Failed: true}}
	h.displayUpdate(w, e)
	h.routes.sending = nil
	h.trackAccepted(catalog.Operation{ID: "one"}, "")
	h.publish()
	require.That(t, !h.routes.paused && !h.snapshot.Meta.QueuePaused, "ACK replay promoted a diagnostic to a pause")

	h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.StateUpdated, State: &driver.StateUpdate{Failed: true}})
	require.That(t, !h.routes.paused && !h.snapshot.Meta.QueuePaused, "state snapshot paused delivery")
	e.Display = &driver.DisplayUpdate{Finished: true, Failed: true}
	h.displayUpdate(w, e)
	require.That(t, h.snapshot.Meta.QueuePaused && !h.routes.paused, "confirmed message failure should preview the pause only")
	h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.TurnStarted, State: &driver.StateUpdate{}})
	require.That(t, !h.snapshot.Meta.QueuePaused && !h.routes.paused, "retry inherited the failure preview")
}

func TestRouteLiveStateSnapshots(t *testing.T) {
	t.Parallel()
	h := liveDisplayHandle(t)
	w := h.routes.writer
	h.routes.sending = nil
	h.trackAccepted(catalog.Operation{ID: "one"}, "")
	e := driver.Event{Source: w.Source(), Kind: driver.TurnStarted, State: &driver.StateUpdate{
		Compacting: new(true),
		Model:      &view.ModelInfo{ID: "model"}, Thinking: new("high"), Stats: &view.Stats{Output: 4}, Working: &view.Working{Active: true},
	}}
	h.displayUpdate(w, e)
	m := h.snapshot.Meta
	require.That(t, m.Compacting && m.Model.ID == "model" && m.Thinking == "high" && m.Stats.Output == 4 && m.Working.Active, m)
	e.Kind, e.State = driver.TurnEnded, &driver.StateUpdate{Compacting: new(false), Failed: true, Working: &view.Working{Present: true}}
	h.displayUpdate(w, e)
	m = h.snapshot.Meta
	require.That(t, !m.Compacting && !m.Working.Active && m.Working.Present && m.QueuePaused && m.Stats.Output == 4 && len(h.routes.turns[""]) == 1, m)
	require.That(t, !h.routes.paused, "display must leave failure handling to settlement")
	h.routes.paused = true
	h.publish()
	h.routes.paused = false
	h.publish()
	require.That(t, !h.snapshot.Meta.QueuePaused, "failure preview outlived the actual pause")
}

func TestRouteLiveIgnoresStaleOperationID(t *testing.T) {
	t.Parallel()
	h := liveDisplayHandle(t)
	h.routes.unkeyedStarted = false
	w := h.routes.writer
	h.routes.sending = &routeInput{op: catalog.Operation{ID: "op-2"}, dispatch: dispatchAwaitReceipt}
	stale := driver.Event{
		Source:      w.Source(),
		Kind:        driver.MessageUpdated,
		OperationID: "op-1",
		Live: &driver.LiveFrame{
			MessageCount: 2,
			Items: []view.Item{
				{ID: "u1", Role: "user", Text: "first", MessageIndex: 1},
				{ID: "a1", Role: "assistant", Text: "reply", MessageIndex: 2},
			},
		},
	}
	h.liveUpdate(stale)
	require.That(t, h.routes.stream.live == nil && h.routes.live.frame == nil, "stale operation live frame polluted active send")
}
