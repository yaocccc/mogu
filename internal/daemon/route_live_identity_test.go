package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func identityHandle(t *testing.T) *handle {
	t.Helper()
	d := &contextRouteReader{Driver: drivertest.New(drivertest.Config{Kind: "pi", Namespace: "test"}), suffix: `
{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":"answer"}}
{"type":"message","id":"u2","parentId":"a","message":{"role":"user","content":"private question"}}
{"type":"message","id":"a2","parentId":"u2","message":{"role":"assistant","content":"answer"}}`}
	reg, err := driver.NewRegistry(driver.Instance{ID: "owner", Kind: "pi", Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	h := &handle{s: &Server{ctx: t.Context(), backends: reg}, jobs: make(chan func(), 1)}
	w, err := h.routes.controller.Open(t.Context(), reg, "owner", driver.OpenRequest{Epoch: 1, CWD: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })
	h.nativeRef = catalog.NativeRef{Instance: "owner", Key: w.Source().Key}
	h.routes.writer, h.routes.epoch, h.routes.tail = w, 1, "system"
	h.routes.unkeyedStarted = true
	h.routes.turns = map[string][]catalog.Operation{"": {{ID: "accepted"}}}
	return h
}

func identityFrame(h *handle, turn string) driver.Event {
	return driver.Event{Source: h.routes.writer.Source(), Kind: driver.MessageUpdated, TurnID: turn,
		Live: &driver.LiveFrame{MessageCount: 2, Items: []view.Item{
			{ID: "question-block", Role: "user", MessageIndex: 1, Text: "private question"},
			{ID: "answer-block", Role: "assistant", MessageIndex: 2, Text: "answer"},
		}}}
}

func readIdentity(t *testing.T, h *handle, through string) {
	t.Helper()
	h.readRouteThrough(through)
	require.That(t, h.routes.history.active())
	h.ops.Wait()
	(<-h.jobs)()
	require.That(t, h.routes.tail == through, h.routes.tail)
}

func TestRouteLiveIdentityAcrossRuns(t *testing.T) {
	t.Parallel()
	for _, order := range []string{"history-first", "run-first"} {
		t.Run(order, func(t *testing.T) {
			h := identityHandle(t)
			w := h.routes.writer
			first := identityFrame(h, "one")
			h.displayUpdate(w, first)
			old := h.snapshot
			h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.TurnEnded})
			h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.HistoryStable, TurnID: "one", ItemID: "a"})
			if order == "history-first" {
				readIdentity(t, h, "a")
			}
			h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.TurnStarted, State: &driver.StateUpdate{}})
			require.That(t, len(h.snapshot.Items) == 2 && h.snapshot.Meta.MessageCount == 2, "start lost a published run")
			next := identityFrame(h, "two")
			h.displayUpdate(w, next)
			s := h.snapshot
			require.That(t, len(s.Items) == 4 && s.Meta.MessageCount == 4 && s.Items[3].MessageIndex == 4, s.Items)
			require.That(t, s.Items[2].ID != old.Items[0].ID && s.Items[3].ID != old.Items[1].ID, "reused published identity", s.Items)
			if order == "run-first" {
				readIdentity(t, h, "a")
			}
			h.displayUpdate(w, next)
			h.replayDisplay()
			h.publish()
			got := h.snapshot
			require.That(t, len(got.Items) == 4 && got.Meta.MessageCount == 4 && h.state.MessageCount == 2, got.Items)
			require.That(t, got.Items[1].ID == old.Items[1].ID && got.Items[3].ID == s.Items[3].ID, "display ID changed at handoff")
			require.That(t, old.Items[1].ID == next.Live.Items[1].ID && next.Live.Items[1].MessageIndex == 2)
		})
	}
}

func TestRouteLiveIdentityPartialRead(t *testing.T) {
	t.Parallel()
	h := identityHandle(t)
	w := h.routes.writer
	ev := identityFrame(h, "one")
	h.displayUpdate(w, ev)
	readIdentity(t, h, "u")
	h.displayUpdate(w, ev)
	require.That(t, len(h.snapshot.Items) == 2 && h.snapshot.Meta.MessageCount == 2 && h.snapshot.Items[1].MessageIndex == 2, h.snapshot.Items)
	readIdentity(t, h, "a")
	h.replayDisplay()
	h.publish()
	require.That(t, len(h.snapshot.Items) == 2 && h.snapshot.Meta.MessageCount == 2 && h.routes.live.frame == nil, h.snapshot.Items)
}

func TestRouteLiveIdentityBeforeAcceptance(t *testing.T) {
	t.Parallel()
	h := identityHandle(t)
	h.routes.turns, h.routes.sending = nil, &routeInput{}
	ev := identityFrame(h, "one")
	h.displayUpdate(h.routes.writer, ev)
	require.That(t, len(h.snapshot.Items) == 0)
	readIdentity(t, h, "a")
	h.routes.sending = nil
	h.trackAccepted(catalog.Operation{ID: "fast"}, "")
	h.displayUpdate(h.routes.writer, ev)
	h.replayDisplay()
	h.publish()
	require.That(t, len(h.snapshot.Items) == 2 && h.snapshot.Meta.MessageCount == 2 && h.snapshot.Items[0].ID == "u/0", h.snapshot.Items)
}

func TestRouteLiveIdentityFencedRead(t *testing.T) {
	t.Parallel()
	h := identityHandle(t)
	w := h.routes.writer
	h.displayUpdate(w, identityFrame(h, "one"))
	h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.TurnEnded})
	h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.HistoryStable, TurnID: "one", ItemID: "a"})
	h.readRouteThrough("a")
	h.ops.Wait()
	start := driver.Event{Source: w.Source(), Seq: 9, Kind: driver.TurnStarted, State: &driver.StateUpdate{}}
	h.observeRouteHistory(start)
	h.displayUpdate(w, start)
	h.displayUpdate(w, identityFrame(h, "two"))
	live := h.snapshot
	(<-h.jobs)()
	require.That(t, h.routes.tail == "system" && h.routes.stableN == 0 && len(h.snapshot.Items) == 4, "old read crossed the start fence")
	h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.TurnEnded})
	h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.HistoryStable, TurnID: "two", ItemID: "a2"})
	readIdentity(t, h, "a2")
	h.replayDisplay()
	h.publish()
	got := h.snapshot
	require.That(t, h.routes.stableN == 4 && len(got.Items) == 4 && got.Meta.MessageCount == 4 && got.Items[1].ID == live.Items[1].ID &&
		got.Items[3].ID == live.Items[3].ID && got.Items[0].ID == "u/0" && got.Items[2].ID == "u2/0", got.Items)
}

func TestRouteLiveIdentityLateCorrection(t *testing.T) {
	t.Parallel()
	h := identityHandle(t)
	w := h.routes.writer
	ev := identityFrame(h, "one")
	ev.Live.Items[1].Text = "partial"
	h.displayUpdate(w, ev)
	h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.TurnEnded})
	h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.HistoryStable, TurnID: "one", ItemID: "a"})
	h.readRouteThrough("a")
	h.ops.Wait()
	h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.TurnStarted, State: &driver.StateUpdate{}})
	h.displayUpdate(w, identityFrame(h, "two"))
	(<-h.jobs)()
	got := h.snapshot
	require.That(t, len(got.Items) == 4 && got.Meta.MessageCount == 4 && got.Items[1].ID == "a/0" && got.Items[1].Text == "answer", got.Items)
}

func TestRouteLiveIdentityNativeDuringStream(t *testing.T) {
	t.Parallel()
	h := identityHandle(t)
	w := h.routes.writer
	ev := identityFrame(h, "one")
	ev.Live.Items[1].ID = "u/0"
	ev.Live.Items[0].Text = "later"
	h.displayUpdate(w, ev)
	readIdentity(t, h, "u")
	got := h.snapshot
	require.That(t, len(got.Items) == 3 && got.Items[0].ID == "u/0" && got.Items[2].ID != "u/0", got.Items)
	h.displayUpdate(w, ev)
	require.That(t, h.snapshot.Items[2].ID == got.Items[2].ID && ev.Live.Items[1].ID == "u/0")
}

func TestRouteLiveIdentityNativeCursorWins(t *testing.T) {
	t.Parallel()
	h := identityHandle(t)
	w := h.routes.writer
	ev := identityFrame(h, "one")
	ev.Live.Items[1].ID = "future-cursor"
	h.displayUpdate(w, ev)
	readIdentity(t, h, "a")
	old := h.snapshot
	require.That(t, old.Items[0].ID == "u/0" && old.Items[1].ID == "future-cursor", old.Items)
	data := session.ProjectedSpan{History: driver.History{Through: "cursor"}, MessageCount: 1, ItemEntries: []string{"cursor"},
		Items: []view.Item{{Role: "user", Text: "new", MessageIndex: 1, ID: "future-cursor"}}}
	h.applyRouteHistory(data, true)
	h.applyRouteHistory(data, true)
	got := h.snapshot
	require.That(t, len(got.Items) == 3 && got.Meta.MessageCount == 3 && got.Items[1].ID == "a/0" && got.Items[2].ID == "future-cursor", got.Items)
	require.That(t, old.Items[1].ID == "future-cursor" && data.Items[0].ID == "future-cursor" && data.ItemEntries[0] == "cursor")
}

func TestRouteLiveIdentityUnboundTool(t *testing.T) {
	t.Parallel()
	h := identityHandle(t)
	w := h.routes.writer
	ev := identityFrame(h, "one")
	tool := view.Item{ID: "opaque-tool", Role: "tool", ToolID: "native-call", Running: true}
	ev.Live.Items = append(ev.Live.Items, tool)
	h.displayUpdate(w, ev)
	readIdentity(t, h, "a")
	h.displayUpdate(w, ev)
	got := h.snapshot
	require.That(t, len(got.Items) == 3 && got.Meta.MessageCount == 2 && got.Items[2].ID == tool.ID && got.Items[2].ToolID == tool.ToolID, got.Items)
	h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.TurnEnded})
	h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.HistoryStable, TurnID: "one", ItemID: "result"})
	saved := tool
	saved.MessageIndex, saved.Running, saved.HasResult = 1, false, true
	h.applyRouteHistory(session.ProjectedSpan{History: driver.History{Through: "result"}, MessageCount: 1, Items: []view.Item{saved}}, true)
	got = h.snapshot
	require.That(t, len(got.Items) == 3 && got.Items[2].ID == tool.ID && got.Items[2].HasResult && h.routes.live.frame == nil, got.Items)
}

func TestRouteLiveIdentityEmptySuffix(t *testing.T) {
	t.Parallel()
	h := identityHandle(t)
	w := h.routes.writer
	h.displayUpdate(w, identityFrame(h, "one"))
	h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.TurnEnded})
	h.finishDisplay(driver.Event{Source: w.Source(), Kind: driver.HistoryStable, TurnID: "one", ItemID: "checkpoint"})
	h.applyRouteHistory(session.ProjectedSpan{History: driver.History{Through: "checkpoint"}}, true)
	require.That(t, h.routes.stableN == 0 && len(h.snapshot.Items) == 2 && h.snapshot.Meta.MessageCount == 2, h.snapshot.Items)
}
