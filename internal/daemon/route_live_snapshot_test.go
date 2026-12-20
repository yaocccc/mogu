package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func liveSnapshotReceipt(h *handle, base driver.ToolSnapshot) view.Item {
	card := view.Item{ID: "tool:" + base.ToolID, Role: "tool", ToolID: base.ToolID, ToolName: base.ToolName, HasResult: true, Details: base.Details}
	h.liveUpdate(driver.Event{Source: h.routes.writer.Source(), Kind: driver.ToolUpdated, ItemID: base.ToolID,
		Live:    &driver.LiveFrame{Items: []view.Item{card}},
		Display: &driver.DisplayUpdate{ToolName: base.ToolName, Finished: true, Details: base.Details},
		State:   &driver.StateUpdate{Snapshot: &base}})
	return card
}

func TestRouteLiveSnapshotGate(t *testing.T) {
	h := liveDisplayHandle(t)
	src := h.routes.writer.Source()
	base := driver.ToolSnapshot{ToolID: "call", ToolName: "inspect", BatchID: "batch", Revision: 1, Details: []byte(`{"n":1}`)}
	card := liveSnapshotReceipt(h, base)
	next := base
	next.Revision, next.Details = 2, []byte(`{"n":2}`)
	update := driver.Event{Source: src, Kind: driver.StateUpdated, State: &driver.StateUpdate{Snapshot: &next}}
	h.liveUpdate(update)
	require.That(t, len(h.snapshot.Items) == 0 && len(h.toolUpdates) == 0, "unaccepted send leaked a snapshot")
	h.routes.sending = nil
	h.trackAccepted(catalog.Operation{ID: "one"}, "")
	h.publish()
	before := h.captureSnapshot()
	require.That(t, len(before.Items) == 1 && string(before.Items[0].Details) == `{"n":2}` && string(card.Details) == `{"n":1}`, before)
	last := base
	last.Revision, last.Details = 3, []byte(`{"n":3}`)
	update.State = &driver.StateUpdate{Snapshot: &last}
	update.Source.Epoch++
	h.liveUpdate(update)
	require.That(t, h.snapshot.Revision == before.Revision, "stale epoch updated card")
	update.Source = src
	h.liveUpdate(update)
	require.That(t, string(h.snapshot.Items[0].Details) == `{"n":3}` && string(before.Items[0].Details) == `{"n":2}`, h.snapshot)
}

func TestRouteLiveSnapshotDuringPendingSend(t *testing.T) {
	for _, outcome := range []string{"reject", "accept"} {
		t.Run(outcome, func(t *testing.T) {
			h := liveDisplayHandle(t)
			old := driver.ToolSnapshot{ToolID: "old", ToolName: "inspect", BatchID: "first", Revision: 1, Details: []byte(`{"n":1}`)}
			liveSnapshotReceipt(h, old)
			tailAccept(h)
			tailEnd(h, "", driver.TurnCompleted)
			delete(h.routes.turns, "")

			h.routes.sending = &routeInput{}
			h.routes.unkeyedStarted = true
			fresh := old
			fresh.ToolID, fresh.BatchID = "new", "second"
			liveSnapshotReceipt(h, fresh)
			for _, s := range []driver.ToolSnapshot{fresh, old} {
				s.Revision, s.FinishedAt, s.Details = 2, 1, []byte(`{"n":2}`)
				h.liveUpdate(driver.Event{Source: h.routes.writer.Source(), Kind: driver.StateUpdated, State: &driver.StateUpdate{Snapshot: &s}})
			}
			if items := h.snapshot.Items; len(items) != 1 || items[0].ToolID != "old" || string(items[0].Details) != `{"n":2}` || h.toolUpdates["new"] != nil {
				t.Errorf("pending send: want only the updated old card, got %+v", items)
			}

			if outcome == "reject" {
				h.routes.sending = nil
				h.routes.discardUnacceptedDisplay()
				h.publish()
				require.That(t, len(h.snapshot.Items) == 1 && h.toolUpdates["new"] == nil, h.snapshot)
			} else {
				tailAccept(h)
				require.That(t, len(h.snapshot.Items) == 2 && h.snapshot.Items[1].ToolID == "new" && string(h.snapshot.Items[1].Details) == `{"n":2}`, h.snapshot)
			}
			require.That(t, h.snapshot.Items[0].ToolID == "old" && string(h.snapshot.Items[0].Details) == `{"n":2}`, h.snapshot)
		})
	}
}
