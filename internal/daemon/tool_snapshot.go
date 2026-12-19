package daemon

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/view"
)

// Only a live, top-level tool end can opt its result into later snapshots.
// The plugin owns the meaning of the payload; the actor only checks identity
// and ordering. In particular, replaying a receipt cannot grant a recording.
type snapshotVersion struct {
	Background                bool
	OriginToolCallID, BatchID string
	Revision, FinishedAt      uint64
}

type backgroundTool struct {
	name    string
	epoch   uint64
	version snapshotVersion
	base    json.RawMessage
	details json.RawMessage
	pending bool
	index   int
}

func (h *handle) trackBackgroundTool(r *pirpc.ToolReport) {
	if r.Start {
		delete(h.toolUpdates, r.ToolID)
	}
	if !r.End || r.ToolID == "" || r.ToolName == "" || !bytes.Contains(r.Details, []byte(`"background"`)) {
		return
	}
	var v snapshotVersion
	if json.Unmarshal(r.Details, &v) != nil || !v.Background || v.OriginToolCallID != r.ToolID || v.BatchID == "" || v.FinishedAt != 0 {
		return
	}
	maputil.Put(&h.toolUpdates, r.ToolID, &backgroundTool{name: r.ToolName, epoch: h.routes.epoch, version: v, base: r.Details})
}

func (h *handle) updateBackgroundTool(s *pirpc.ToolSnapshot) {
	t := h.toolUpdates[s.ToolCallID]
	if t == nil || t.epoch != h.routes.epoch || t.name != s.ToolName || t.version.FinishedAt != 0 {
		return
	}
	var v snapshotVersion
	if json.Unmarshal(s.Details, &v) != nil || !v.Background || v.OriginToolCallID != s.ToolCallID || v.BatchID != t.version.BatchID || v.Revision <= t.version.Revision {
		return
	}
	t.version, t.details, t.pending = v, s.Details, true
}

// A native refresh (even one already in flight) still contains the receipt.
// Replace only its details, never tool output, busy state or retained snapshots.
func (h *handle) projectBackgroundTools() {
	items := h.state.Items
	for id, t := range h.toolUpdates {
		if t.index >= len(items) || items[t.index].ToolID != id {
			t.index = slices.IndexFunc(items, func(item view.Item) bool { return item.ToolID == id })
		}
		if t.index < 0 || h.routes.epoch != t.epoch {
			delete(h.toolUpdates, id)
			continue
		}
		item := &items[t.index]
		if item.Role != "tool" || item.ToolName != t.name || item.Error || item.Running || !item.HasResult {
			delete(h.toolUpdates, id)
			continue
		}
		if t.details == nil || bytes.Equal(item.Details, t.details) {
			continue
		}
		if !bytes.Equal(item.Details, t.base) {
			var v snapshotVersion
			if json.Unmarshal(item.Details, &v) != nil || !v.Background || v.OriginToolCallID != id || v.BatchID != t.version.BatchID || v.Revision >= t.version.Revision {
				delete(h.toolUpdates, id)
				continue
			}
		}
		if len(h.snapshot.Items) != 0 && &items[0] == &h.snapshot.Items[0] {
			items = slices.Clone(items)
		}
		items[t.index].Details = t.details
		if t.pending {
			t.pending = false
			h.observeChildCall(&pirpc.ToolReport{ToolID: id, ToolName: t.name, End: true, Details: t.details})
			if u, ok := h.working.Extensions.(*toolUsage); ok {
				u.ApplyToolDetails(t.name, id, t.details)
			}
		}
	}
	h.state.Items = items
}
