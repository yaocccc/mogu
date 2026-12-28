package daemon

import (
	"slices"

	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/view"
)

// Presentation only. Keep native history, tool updates, approvals and fork
// cursors intact. The caller's grant, not message text, identifies a report.
type quietItems struct {
	reports map[string]bool // private operations dispatched by this handle
	tools   []string        // exact native names granted to this writer
	rows    map[string]bool // confirmed native rows
}

func (q *quietItems) hidden(v view.Item) bool {
	if v.Error {
		return false
	}
	switch v.Role {
	case "user":
		return q.reports[v.OperationID] || q.rows[v.ID]
	case "tool":
		return slices.Contains(q.tools, v.ToolName) || q.rows[v.ID]
	}
	return false
}

func (q *quietItems) visible(items []view.Item) []view.Item {
	if len(q.reports) == 0 && len(q.rows) == 0 && len(q.tools) == 0 {
		return items
	}
	if slices.ContainsFunc(items, q.hidden) {
		return slices.DeleteFunc(slices.Clone(items), q.hidden)
	}
	return items
}

func (h *handle) restoreQuiet(items []view.Item) {
	if h.logicalID == "" || h.s.index == nil {
		return
	}
	var ids []string
	for _, v := range items {
		if v.Role == "user" || v.Role == "tool" {
			ids = append(ids, v.ID)
		}
	}
	if len(ids) != 0 {
		rows, _ := h.s.index.QuietRows(h.s.ctx, h.logicalID, ids)
		for _, id := range rows {
			maputil.Put(&h.quiet.rows, id, true)
		}
	}
}

func (h *handle) rememberQuiet(items []view.Item) {
	if len(h.quiet.reports) == 0 && len(h.quiet.tools) == 0 {
		return
	}
	var ids []string
	for _, v := range items {
		if v.ID != "" && !h.quiet.rows[v.ID] && h.quiet.hidden(v) {
			ids = append(ids, v.ID)
		}
	}
	h.rememberQuietIDs(ids)
}

func (h *handle) rememberQuietIDs(ids []string) {
	if len(ids) == 0 {
		return
	}
	for _, id := range ids {
		maputil.Put(&h.quiet.rows, id, true)
	}
	_ = h.s.index.RememberQuiet(h.s.ctx, h.logicalID, ids)
}
