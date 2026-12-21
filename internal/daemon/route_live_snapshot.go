package daemon

import (
	"bytes"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/maputil"
)

func (l *routeLive) registerSnapshot(e driver.Event) {
	s, d := e.State.Snapshot, e.Display
	// History can preserve a receipt but never register one.
	if d == nil || !d.Finished || d.Failed || e.ItemID != s.ToolID || d.ToolName != s.ToolName ||
		!bytes.Equal(d.Details, s.Details) || l.tools[s.ToolID] || !s.MatchesReceipt(l.frame) {
		return
	}
	maputil.Put(&l.snapshots, s.ToolID, &backgroundTool{
		name: s.ToolName, epoch: e.Source.Epoch, base: s.Details,
		grant: e.Report != nil && e.Report.End && e.Report.ToolID == s.ToolID &&
			e.Report.ToolName == s.ToolName && bytes.Equal(e.Report.Details, s.Details),
		version: snapshotVersion{Background: true, OriginToolCallID: s.ToolID, BatchID: s.BatchID, Revision: s.Revision},
	})
}

func (h *handle) liveSnapshot(e driver.Event) {
	r := &h.routes
	if l := r.stream.live; l != nil {
		h.applyLiveSnapshot(&l.routeLive, e)
		if l.shown {
			return // The stream already shares the published registrations.
		}
	}
	// A private stream may be discarded. Independently validate the update
	// against the published receipts so only earlier calls advance there.
	h.applyLiveSnapshot(&r.live, e)
}

func (h *handle) applyLiveSnapshot(l *routeLive, e driver.Event) {
	s := e.State.Snapshot
	t := l.snapshots[s.ToolID]
	if e.Kind != driver.StateUpdated || t == nil || t.epoch != e.Source.Epoch || t.name != s.ToolName ||
		t.version.FinishedAt != 0 || t.version.BatchID != s.BatchID || t.version.Revision >= s.Revision {
		return
	}
	previous := t.details
	t.pending = t.grant
	t.details, t.version.Revision, t.version.FinishedAt = s.Details, s.Revision, s.FinishedAt
	if w, usage := l.state.Working, e.State.Working; w != nil && usage != nil && w.Started == usage.Started {
		updated := *w
		updated.Input, updated.Output = usage.Input, usage.Output
		l.state.Working = &updated
	}
	if l.shown {
		h.routes.live.state.Working = l.state.Working
		// The previous details were already verified. Patch that exact slot
		// without decoding the plugin payload again. A changed history row
		// instead needs the normal receipt reconciliation.
		if i := t.index; i >= 0 && i < len(h.state.Items) && previous != nil {
			item := h.state.Items[i]
			if item.ToolID == s.ToolID && item.ToolName == s.ToolName && item.Role == "tool" &&
				item.HasResult && !item.Running && !item.Error && bytes.Equal(item.Details, previous) {
				item.Details = s.Details
				if t.pending {
					t.pending = false
					h.observeChildCall(&driver.ToolReport{ToolID: s.ToolID, ToolName: s.ToolName, End: true, Details: s.Details})
				}
				h.publishStreamItem(i, item)
				return
			}
		}
		h.publish()
	}
}
