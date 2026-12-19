package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestRouteLiveSnapshotGate(t *testing.T) {
	h := liveDisplayHandle(t)
	src := h.routes.writer.Source()
	base := driver.ToolSnapshot{ToolID: "call", ToolName: "inspect", BatchID: "batch", Revision: 1, Details: []byte(`{"n":1}`)}
	card := view.Item{ID: "tool:call", Role: "tool", ToolID: base.ToolID, ToolName: base.ToolName, HasResult: true, Details: base.Details}
	h.liveUpdate(driver.Event{Source: src, Kind: driver.ToolUpdated, ItemID: base.ToolID,
		Live:    &driver.LiveFrame{Items: []view.Item{card}},
		Display: &driver.DisplayUpdate{ToolName: base.ToolName, Finished: true, Details: base.Details},
		State:   &driver.StateUpdate{Snapshot: &base}})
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
