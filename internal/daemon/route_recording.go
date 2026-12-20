package daemon

import (
	"bytes"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/maputil"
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
	if l.reports == nil || !l.reports.current(h) {
		l.reports = &liveChildReports{writer: h.routes.writer, epoch: h.routes.epoch}
	}
	if len(l.reports.grants) >= liveTailRows {
		if _, retained := l.reports.grants[id]; !retained {
			return
		}
	}
	gap := !report.Start && !report.End && report.ToolName == "" && len(report.Details) == 0
	if !report.Start {
		prior := l.reports
		if _, touched := prior.grants[id]; !touched && l.shown && h.childReports.current(h) {
			prior = &h.childReports
			maputil.Put(&l.reports.grants, id, prior.grants[id])
		}
		if report.ToolName == "" && l.snapshots[id] == nil {
			// A start or a result without a recording has an empty set.
			// Only a previously granted name can survive one or more gaps.
			grants := prior.grants[id]
			unconfirmed := grants != nil && len(grants) == 0
			if len(report.Details) != 0 || !unconfirmed {
				report.ToolName = prior.names[id]
			}
		}
		if !l.matchesReport(e, report) {
			report = driver.ToolReport{ToolID: id, End: true}
		}
	}
	h.observeReport(l.reports, &report)
	// Publish every revocation. A gap retains only the name (nil grants);
	// an unconfirmed name needs a fresh result before it can survive a gap.
	if l.reports.grants[id] == nil {
		var grants map[int]*childGrant
		if !gap && l.reports.names[id] != "" {
			grants = make(map[int]*childGrant)
		}
		maputil.Put(&l.reports.grants, id, grants)
	}
}

// Only one retained row, in this event's part of the live tail, may
// corroborate the report. A previous frame is never evidence of a result.
func (l *routeLive) matchesReport(e driver.Event, r driver.ToolReport) bool {
	if l.tools[r.ToolID] || r.ToolName == "" || l.frame == nil {
		return false
	}
	if e.Live == nil {
		// A malformed partial can revoke without publishing a frame.
		return e.Kind == driver.StateUpdated && e.ItemID == "" && e.TurnID == l.displayTurn &&
			e.Report.ToolName == "" && len(r.Details) == 0 && !r.End
	}
	if e.Kind != driver.ToolUpdated || e.ItemID != r.ToolID {
		return false
	}
	found := false
	for n, i := range l.frame.Items {
		if i.Role != "tool" || i.ToolID != r.ToolID {
			continue
		}
		if found || n < len(l.frame.Items)-l.current().rows || i.ToolName != r.ToolName || i.Running == r.End ||
			!i.HasResult || i.Error || len(r.Details) != 0 && !bytes.Equal(i.Details, r.Details) {
			return false
		}
		found = true
	}
	return found
}

func (h *handle) commitLiveReports(l *routeLive) {
	if !l.shown {
		for id := range h.childReports.names {
			if len(h.childReports.grants[id]) == 0 {
				delete(h.childReports.grants, id)
			}
		}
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
		if len(grants) != 0 || grants != nil && live.names[id] != "" {
			maputil.Put(&live.grants, id, grants)
		}
	}
}
