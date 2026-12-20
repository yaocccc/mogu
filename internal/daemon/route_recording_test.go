package daemon

import (
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestRouteRecordingAdmission(t *testing.T) {
	fixture, q := childFixture(t)
	item := fixture.state.Items[0]
	item.ID, item.MessageIndex, item.Running, item.HasResult = "tool:call", 1, true, true
	for _, mode := range []string{"refused", "accepted", "display-only", "wrong-tool", "revoked", "reused"} {
		t.Run(mode, func(t *testing.T) {
			h := liveDisplayHandle(t)
			h.s.plugins.views.Store(childRegistry(t, "audit.transcript"))
			e := tailStart(h, "turn", item)
			e.Kind, e.ItemID = driver.ToolUpdated, item.ToolID
			e.Report = &driver.ToolReport{ToolID: item.ToolID, ToolName: item.ToolName, Details: item.Details}
			if mode == "display-only" {
				e.Report = nil
			} else if mode == "wrong-tool" {
				e.Report.ToolName = "other"
			}
			h.displayUpdate(h.routes.writer, e)
			require.That(t, len(h.childReports.grants) == 0 && len(h.snapshot.Items) == 0, "private stream published authority")
			if mode == "refused" {
				h.routes.sending = nil
				h.routes.discardUnacceptedDisplay()
				h.publish()
				require.That(t, len(h.childReports.grants) == 0 && len(h.snapshot.Items) == 0, "rejected stream published authority")
				return
			}
			tailAccept(h)
			require.That(t, len(h.snapshot.Items) == 1 && h.snapshot.Items[0].ID == item.ID, h.snapshot.Items)
			got, err := h.subsessionTask(q)
			if mode == "display-only" || mode == "wrong-tool" {
				require.That(t, err != nil && err.Code == proto.CodeNotFound, "display inferred permission", err)
				return
			}
			require.That(t, err == nil && got.Transcript.ID == childID, got, err)
			previous := got.binding(h.routes.epoch)
			if mode == "revoked" {
				h.displayUpdate(h.routes.writer, driver.Event{Kind: driver.StateUpdated, Source: e.Source, TurnID: e.TurnID, State: &driver.StateUpdate{},
					Report: &driver.ToolReport{ToolID: item.ToolID, End: true}})
				_, err = h.subsessionTask(q)
				require.That(t, err != nil && err.Code == proto.CodeNotFound, "malformed end did not revoke", err)
				return
			}
			if mode == "reused" {
				start := e
				start.Report = &driver.ToolReport{ToolID: item.ToolID, ToolName: item.ToolName, Start: true}
				h.displayUpdate(h.routes.writer, start)
				_, err = h.subsessionTask(q)
				require.That(t, err != nil && err.Code == proto.CodeNotFound, "start inherited prior grants")
			}
			// Another update may repeat the descriptor without constituting a
			// different call. Only an actual restart invalidates that cache.
			report := *e.Report
			report.Details = slices.Clone(report.Details)
			e.Report = &report
			h.displayUpdate(h.routes.writer, e)
			next, err := h.subsessionTask(q)
			require.That(t, err == nil && (next.binding(h.routes.epoch) == previous) == (mode == "accepted"),
				"incorrect occurrence lifetime", mode, err)
		})
	}
}
