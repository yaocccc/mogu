package daemon

import (
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/session"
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

func (q quietItems) visible(items []view.Item, stable int) []view.Item {
	// A new writer's grant cannot retroactively identify an older tool.
	start := 0
	if len(q.rows) == 0 && len(q.reports) == 0 {
		if len(q.tools) == 0 {
			return items
		}
		start = stable
	}
	grant := q.tools
	q.tools = nil
	var out []view.Item
	for i := start; i < len(items); i++ {
		if i == stable {
			q.tools = grant
		}
		if q.hidden(items[i]) {
			if out == nil {
				out = make([]view.Item, i, len(items)-1)
				copy(out, items[:i])
			}
		} else if out != nil {
			out = append(out, items[i])
		}
	}
	if out == nil {
		return items
	}
	return out
}

// User markers are scoped to authenticated native cursors. In particular,
// never restore legacy user display IDs recorded by ordinal alignment.
func quietUser(cursor string) string { return "user:" + cursor }

func (q *quietItems) mark(id string) { maputil.Put(&q.rows, id, true) }

func (h *handle) quietKey(v view.Item) string {
	if v.Role == "tool" {
		return v.ID
	}
	if cursor := h.routes.forkEntries[v.ID]; v.Role == "user" && cursor != "" {
		return quietUser(cursor)
	}
	return ""
}

func (h *handle) restoreQuiet(items []view.Item) {
	if h.logicalID == "" || h.s.index == nil {
		return
	}
	var ids []string
	var display map[string]string
	for _, v := range items {
		if key := h.quietKey(v); key != "" {
			ids = append(ids, key)
			maputil.Put(&display, key, v.ID)
		}
	}
	if len(ids) != 0 {
		rows, _ := h.s.index.QuietRows(h.s.ctx, h.logicalID, ids)
		for _, id := range rows {
			h.quiet.mark(display[id])
		}
	}
}

func (h *handle) rememberQuiet(items []view.Item) {
	if len(h.quiet.reports) == 0 && len(h.quiet.tools) == 0 {
		return
	}
	var ids []string
	for _, v := range items {
		if !h.quiet.rows[v.ID] && h.quiet.hidden(v) {
			if key := h.quietKey(v); key != "" {
				h.quiet.mark(v.ID)
				ids = append(ids, key)
			}
		}
	}
	h.storeQuiet(ids)
}

func (l *routeLive) hasReportEcho() bool {
	for _, part := range slices.Backward(l.parts) {
		for _, op := range part.reports {
			if op != "" {
				return true
			}
		}
		if !part.sameSend {
			break
		}
	}
	return false
}

func (h *handle) rememberStoppedReports(span session.ProjectedSpan) {
	l := h.routes.stream.live
	var ids []string
	for i, v := range span.Items {
		key, cursor := span.UserEchoes[v.ID], span.ItemEntries[i]
		if v.Role != "user" || key == "" || cursor == "" || l.reportOperation(len(l.parts)-1, key) == "" {
			continue
		}
		h.quiet.mark(v.ID)
		ids = append(ids, quietUser(cursor))
	}
	h.storeQuiet(ids)
}

func (h *handle) storeQuiet(ids []string) {
	if len(ids) != 0 {
		_ = h.s.index.RememberQuiet(h.s.ctx, h.logicalID, ids)
	}
}

// Snapshot for asynchronous exports. The selected fork or handoff may
// contain only a subset of these native entries.
func (h *handle) quietUsers() map[string]bool {
	var users map[string]bool
	for id := range h.quiet.rows {
		if cursor := h.routes.forkEntries[id]; cursor != "" {
			maputil.Put(&users, cursor, true)
		}
	}
	return users
}
