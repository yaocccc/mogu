package daemon

import (
	"bytes"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/view"
)

// Permission is derived at the occurrence, never by scanning a cumulative
// frame or persisted history. A private stream may still be rejected.
func (h *handle) recordLiveReport(l *routeLive, e driver.Event) {
	report := *e.Report
	id := report.ToolID
	if id == "" || len(id) > 4096 || h.routes.writer == nil || e.Source != h.routes.writer.Source() {
		return
	}
	if report.Start {
		delete(l.snapshots, id)
	}
	if l.reports == nil {
		l.reports = &liveChildReports{writer: h.routes.writer, epoch: h.routes.epoch}
	}
	if len(l.reports.grants) >= liveTailRows {
		if _, retained := l.reports.grants[id]; !retained {
			return
		}
	}
	if !report.Start && len(report.Details) != 0 {
		name := report.ToolName
		if name == "" {
			name = l.reports.names[id]
			if _, touched := l.reports.grants[id]; !touched && l.shown && h.childReports.current(h) {
				name = h.childReports.names[id]
			}
		}
		if e.Kind != driver.ToolUpdated || e.ItemID != id || l.tools[id] || l.frame == nil ||
			!slices.ContainsFunc(l.frame.Items, func(i view.Item) bool {
				return i.Role == "tool" && i.ToolID == id && i.ToolName == name && i.Running != report.End &&
					i.HasResult && !i.Error && bytes.Equal(i.Details, report.Details)
			}) {
			report = driver.ToolReport{ToolID: id, End: true}
		} else {
			report.ToolName = name
		}
	}
	if l.shown && h.childReports.current(h) && !report.Start {
		maputil.Put(&l.reports.grants, id, h.childReports.grants[id])
	}
	h.observeReport(l.reports, &report)
	// Include revocations and missing reports in the set to publish.
	if l.reports.grants[id] == nil {
		maputil.Put(&l.reports.grants, id, nil)
	}
}

func (h *handle) commitLiveReports(l *routeLive) {
	if !l.shown {
		h.childReports.names = nil
	}
	pending := l.reports
	l.reports = nil
	if pending == nil || !pending.current(h) {
		return
	}
	live := &h.childReports
	if !live.current(h) {
		*live = liveChildReports{writer: h.routes.writer, epoch: h.routes.epoch}
	}
	// Merge only the affected calls: detached recordings may have advanced
	// independently while admission was pending.
	for id, grants := range pending.grants {
		delete(live.grants, id)
		delete(live.names, id)
		if name := pending.names[id]; name != "" && len(live.names) < 1024 {
			maputil.Put(&live.names, id, name)
		}
		if grants != nil {
			maputil.Put(&live.grants, id, grants)
		}
	}
}
