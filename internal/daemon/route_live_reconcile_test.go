package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func tailRead(h *handle, through string, items ...view.Item) {
	data := session.ProjectedSpan{History: driver.History{Through: through}, Items: items}
	for _, v := range items {
		data.MessageCount = max(data.MessageCount, v.MessageIndex)
	}
	h.applyRouteHistory(data, true)
}

func TestRouteLiveTailDelayedRetry(t *testing.T) {
	h := liveDisplayHandle(t)
	tailAccept(h)
	tailStart(h, "old", tailPair(0)...)
	tailEnd(h, "old-tip", driver.TurnCompleted)
	tailStart(h, "first", tailPair(1)...)
	next := tailStart(h, "retry", view.Item{ID: "a", Role: "assistant", MessageIndex: 1, Text: "success"})
	before := h.captureSnapshot()
	tailRead(h, "checkpoint")
	require.That(t, len(h.snapshot.Items) == 5 && h.routes.stableN == 0)
	tailRead(h, "old-tip", view.Item{ID: "corrected", Role: "assistant", MessageIndex: 1, Text: "corrected"})
	require.That(t, len(h.snapshot.Items) == 4 && h.snapshot.Items[1].Text == "question1" && h.snapshot.Items[3].MessageIndex == 4, h.snapshot.Items)
	tailEnd(h, "new-tip", driver.TurnCompleted)
	tailRead(h, "new-tip", view.Item{ID: "native-u", Role: "user", MessageIndex: 1, Text: "question1"}, view.Item{ID: "native-a", Role: "assistant", MessageIndex: 2, Text: "success"})
	h.displayUpdate(h.routes.writer, next)
	h.publish()
	s := h.snapshot
	require.That(t, len(s.Items) == 3 && s.Meta.MessageCount == 3 && s.Items[2].ID == "native-a" && before.Items[3].Text == "reply1", s.Items)
}

func TestRouteLiveTailTool(t *testing.T) {
	h := liveDisplayHandle(t)
	tailAccept(h)
	tool := view.Item{ID: "tool:call", Role: "tool", ToolID: "call", Running: true}
	tailStart(h, "first", tool)
	next := tailStart(h, "retry", view.Item{ID: "a", Role: "assistant", MessageIndex: 1, Text: "success"})
	overlay := tool
	overlay.ID = "other-display-id"
	tool.MessageIndex, tool.Running, tool.Text = 1, false, "done"
	tailRead(h, "result", tool)
	replay := *next.Live
	replay.Items = append([]view.Item{overlay}, next.Live.Items...)
	next.Live = &replay
	h.displayUpdate(h.routes.writer, next)
	h.publish()
	s := h.snapshot
	require.That(t, len(s.Items) == 2 && s.Items[0].ToolID == "call" && !s.Items[0].Running && s.Items[1].Text == "success", s.Items)
}

func TestRouteLiveTailInterrupted(t *testing.T) {
	h := liveDisplayHandle(t)
	tailAccept(h)
	pair := tailPair(1)
	pair[1].Running = true
	tailStart(h, "first", pair...)
	tailEnd(h, "stopped", driver.TurnInterrupted)
	user := pair[0]
	user.ID = "persisted"
	tailRead(h, "stopped", user)
	s := h.snapshot
	require.That(t, h.routes.stableN == 1 && len(s.Items) == 2 && s.Items[0].ID == "persisted" && s.Items[1].Text == "reply1" && !s.Items[1].Running && s.Items[1].MessageIndex == 2 && s.Meta.MessageCount == 2, s.Items)
}

func TestRouteLiveTailUnrelatedAndNativeCollision(t *testing.T) {
	h := liveDisplayHandle(t)
	tailAccept(h)
	ev := tailStart(h, "first", tailPair(1)...)
	before := h.captureSnapshot()
	tailRead(h, "other", view.Item{ID: before.Items[1].ID, Role: "user", MessageIndex: 1, Text: "different"})
	h.displayUpdate(h.routes.writer, ev)
	h.publish()
	s := h.snapshot
	require.That(t, h.routes.stableN == 1 && len(s.Items) == 3 && s.Items[0].ID != s.Items[2].ID && s.Items[2].MessageIndex == 3 && before.Items[1].ID == s.Items[0].ID, s.Items)
}

func TestRouteLiveTailReadBeforeFirstFrame(t *testing.T) {
	h := liveDisplayHandle(t)
	tailAccept(h)
	w := h.routes.writer
	h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.TurnStarted, State: &driver.StateUpdate{}})
	tailRead(h, "old", view.Item{ID: "old", Role: "assistant", MessageIndex: 1, Text: "earlier"})
	h.displayUpdate(w, identityFrame(h, "new"))
	s := h.snapshot
	require.That(t, h.routes.stableN == 1 && len(s.Items) == 3 && s.Meta.MessageCount == 3 && s.Items[1].Text == "private question" && s.Items[1].MessageIndex == 2, s.Items)
}

func TestRouteLiveTailWindowReplay(t *testing.T) {
	h := liveDisplayHandle(t)
	tailAccept(h)
	pair := tailPair(1)
	pair[0].MessageIndex, pair[1].MessageIndex = 601, 602
	e := tailStart(h, "large", pair...)
	h.applyRouteHistory(session.ProjectedSpan{History: driver.History{Through: "early"}, MessageCount: 600, Items: []view.Item{{ID: "early", Role: "assistant", MessageIndex: 600}}}, true)
	h.displayUpdate(h.routes.writer, e)
	require.That(t, len(h.snapshot.Items) == 3 && h.snapshot.Meta.MessageCount == 602 && h.snapshot.Items[1].MessageIndex == 601, h.snapshot.Items)
	tailRead(h, "user", view.Item{ID: "user", Role: "user", MessageIndex: 1, Text: "question1"})
	h.displayUpdate(h.routes.writer, e)
	require.That(t, h.routes.stableN == 2 && len(h.snapshot.Items) == 3 && h.snapshot.Items[2].Text == "reply1" && h.snapshot.Items[2].MessageIndex == 602, h.snapshot.Items)
}
