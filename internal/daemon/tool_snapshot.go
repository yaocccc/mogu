package daemon

import (
	"bytes"
	"encoding/json"
	"slices"
	"weak"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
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
	grant   bool // controller receipt also had a verified live report
	index   int
	usage   weak.Pointer[toolUsage] // a card may outlive its run, not retain it
}

func (h *handle) observeToolReport(r *driver.ToolReport, project func()) {
	if r.Start {
		delete(h.toolUpdates, r.ToolID)
	} else if r.ToolID != "" && (!r.End || len(r.Details) != 0) {
		background := r.End && r.ToolName != "" && bytes.Contains(r.Details, []byte(`"background"`))
		if !h.projectToolResult(r, background, project) {
			// Revoke this call's grants without remembering a stale name
			// that a later unnamed result could borrow.
			h.observeChildCall(&driver.ToolReport{ToolID: r.ToolID, End: true})
			return
		}
		if background {
			h.trackBackgroundTool(r)
		}
	}
	h.observeChildCall(r)
}

func (h *handle) projectToolResult(r *driver.ToolReport, background bool, project func()) bool {
	name := r.ToolName
	if name == "" && h.childReports.current(h) {
		name = h.childReports.names[r.ToolID]
	}
	if !background && !h.childViews().HasChildren(h.itemDriver(), name) {
		return false
	}
	// A completed card ignores partials, even ones repeating its exact
	// details. Validate the phase as well as the payload at this occurrence.
	project()
	return slices.ContainsFunc(h.state.Items, func(i view.Item) bool {
		return i.Role == "tool" && i.ToolID == r.ToolID && i.ToolName == name && i.Running == !r.End &&
			(len(r.Details) == 0 || i.HasResult && !i.Error && bytes.Equal(i.Details, r.Details))
	})
}

func (h *handle) trackBackgroundTool(r *driver.ToolReport) {
	var v snapshotVersion
	if json.Unmarshal(r.Details, &v) != nil || !v.Background || v.OriginToolCallID != r.ToolID || v.BatchID == "" || v.FinishedAt != 0 {
		return
	}
	u, _ := h.working.Extensions.(*toolUsage)
	maputil.Put(&h.toolUpdates, r.ToolID, &backgroundTool{
		name: r.ToolName, epoch: h.routes.epoch, version: v, base: r.Details, usage: weak.Make(u),
	})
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
			h.observeChildCall(&driver.ToolReport{ToolID: id, ToolName: t.name, End: true, Details: t.details})
			if u := t.usage.Value(); u != nil && u == h.working.Extensions {
				u.ApplyToolDetails(t.name, id, t.details)
			}
		}
	}
	h.state.Items = items
}
