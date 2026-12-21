package daemon

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func startObservedRun(h *handle) {
	h.phase, h.routes.sending, h.routes.unkeyedStarted = proto.PhaseLive, nil, false
	w := h.routes.writer
	h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.TurnStarted, State: &driver.StateUpdate{}})
}

func TestRouteLiveReportOwnership(t *testing.T) {
	for _, outcome := range []string{"observed", "accepted", "rejected"} {
		t.Run(outcome, func(t *testing.T) {
			h, q := childFixture(t)
			w := h.routes.writer
			check := childAccessCheck(t, h, q)
			item := h.state.Items[0]
			item.ID, item.HasResult, item.MessageIndex = "tool:call", true, 1
			if outcome == "observed" {
				// Reuse must revoke even a matching recording from a prior call.
				h.observeToolReports(item.ToolName, item.ToolID, item.Details)
				check(true)
				startObservedRun(h)
			}
			h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.ToolUpdated, TurnID: "display", ItemID: item.ToolID,
				Live:   &driver.LiveFrame{Items: []view.Item{item}, MessageCount: 1},
				Report: &driver.ToolReport{ToolID: item.ToolID, ToolName: item.ToolName, Details: item.Details, End: true},
			})
			check(false)
			switch outcome {
			case "observed":
				require.That(t, h.snapshot.Meta.Busy && len(h.snapshot.Items) == 1 && h.snapshot.Items[0].ID == item.ID, h.snapshot)
				tailEnd(h, "", driver.TurnCompleted)
				require.That(t, !h.snapshot.Meta.Busy, "unsolicited end remained busy")
			case "accepted":
				tailAccept(h)
			case "rejected":
				h.routes.sending = nil
				h.routes.discardUnacceptedDisplay()
			}
			check(outcome == "accepted")
		})
	}
}

func TestRouteLiveObservedReceipt(t *testing.T) {
	h := liveDisplayHandle(t)
	startObservedRun(h)
	base := driver.ToolSnapshot{ToolID: "call", ToolName: "inspect", BatchID: "batch", Revision: 1, Details: []byte(`{"n":1}`)}
	liveSnapshotReceipt(h, base)
	require.That(t, len(h.snapshot.Items) == 1 && h.snapshot.Items[0].ToolID == base.ToolID, h.snapshot)
	next := base
	next.Revision, next.Details = 2, []byte(`{"n":2}`)
	h.liveUpdate(driver.Event{Source: h.routes.writer.Source(), Kind: driver.StateUpdated, State: &driver.StateUpdate{Snapshot: &next}})
	require.That(t, string(h.snapshot.Items[0].Details) == string(base.Details), "observed result authorized a background update")
}

func TestRouteLiveExitAfterSettlement(t *testing.T) {
	h := liveDisplayHandle(t)
	startObservedRun(h)
	require.That(t, h.snapshot.Meta.Busy, "observed turn did not start")
	w := h.routes.writer
	start := driver.Event{Source: w.Source(), Kind: driver.TurnStarted, State: &driver.StateUpdate{}}
	tailEnd(h, "", driver.TurnCompleted)
	require.That(t, !h.snapshot.Meta.Busy, "observed turn did not settle")

	// A departed writer can still be attached during exit processing.
	// Even a new start from its source must not reopen the display.
	h.stopLiveDisplay(true)
	h.displayUpdate(w, start)
	h.publish()
	require.That(t, !h.snapshot.Meta.Busy, "late start revived an exited writer")
}

func TestRouteLiveObservedExit(t *testing.T) {
	h := liveDisplayHandle(t)
	w := h.routes.writer
	startObservedRun(h)
	send := func(text string) {
		h.displayUpdate(w, driver.Event{Source: w.Source(), Kind: driver.MessageUpdated, TurnID: "display",
			Live: &driver.LiveFrame{Items: []view.Item{{ID: "a", Role: "assistant", Running: true, Text: text}}}})
	}
	send("partial")
	require.That(t, h.snapshot.Meta.Busy && !h.canDisplay() && len(h.snapshot.Items) == 1 && h.snapshot.Items[0].Running, h.snapshot)
	// The binding can still be attached while exit is being processed.
	h.stopLiveDisplay(true)
	h.publish()
	send("late")
	s := h.captureSnapshot()
	require.That(t, !s.Meta.Busy && len(s.Items) == 1 && !s.Items[0].Running && s.Items[0].Text == "partial", s)
}
