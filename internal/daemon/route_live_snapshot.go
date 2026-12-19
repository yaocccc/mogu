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
		version: snapshotVersion{Background: true, OriginToolCallID: s.ToolID, BatchID: s.BatchID, Revision: s.Revision},
	})
}

func (h *handle) liveSnapshot(e driver.Event) {
	r := &h.routes
	l := r.stream.live
	if l == nil {
		l = &r.live
	}
	s := e.State.Snapshot
	t := l.snapshots[s.ToolID]
	if e.Kind != driver.StateUpdated || t == nil || t.epoch != e.Source.Epoch || t.name != s.ToolName ||
		t.version.FinishedAt != 0 || t.version.BatchID != s.BatchID || t.version.Revision >= s.Revision {
		return
	}
	previous := t.details
	t.details, t.version.Revision, t.version.FinishedAt = s.Details, s.Revision, s.FinishedAt
	if w, usage := l.state.Working, e.State.Working; w != nil && usage != nil && w.Started == usage.Started {
		updated := *w
		updated.Input, updated.Output = usage.Input, usage.Output
		l.state.Working = &updated
	}
	if l.shown {
		r.live.state.Working = l.state.Working
		// The previous details were already verified. Patch that exact slot
		// without decoding the plugin payload again. A changed history row
		// instead needs the normal receipt reconciliation.
		if i := t.index; i >= 0 && i < len(h.state.Items) && previous != nil {
			item := h.state.Items[i]
			if item.ToolID == s.ToolID && item.ToolName == s.ToolName && item.Role == "tool" &&
				item.HasResult && !item.Running && !item.Error && bytes.Equal(item.Details, previous) {
				item.Details = s.Details
				h.publishStreamItem(i, item)
				return
			}
		}
		h.publish()
	}
}
