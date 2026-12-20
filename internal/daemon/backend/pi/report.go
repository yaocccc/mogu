package pi

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/view"
)

// A malformed optional field cannot keep a previous recording available.
// Recover only enough envelope information to revoke a top-level grant.
func (r *runEvents) invalidRecord(raw json.RawMessage) (driver.Event, bool) {
	var v struct{ Type, ToolCallID, ParentToolCallID string }
	if r.active && json.Unmarshal(raw, &v) == nil && v.ParentToolCallID == "" && v.ToolCallID != "" {
		switch v.Type {
		case "tool_execution_start", "tool_execution_update", "tool_execution_end":
			return r.toolOccurrence(session.ActorRecord{}, driver.ToolReport{ToolID: v.ToolCallID,
				Start: v.Type == "tool_execution_start", End: v.Type == "tool_execution_end"})
		}
	}
	return driver.Event{Kind: driver.BindingError, Text: "invalid Pi event"}, true
}

func (r *runEvents) toolOccurrence(record session.ActorRecord, report driver.ToolReport) (driver.Event, bool) {
	id := report.ToolID
	if id == "" || len(id) > 4096 {
		return driver.Event{}, false
	}
	if _, registered := r.background[id]; registered && !report.Start {
		// An authenticated detached receipt only accepts numbered updates.
		return driver.Event{}, false
	}
	l := &r.live
	name, known := l.reported[id]
	if report.Start {
		delete(r.background, id)
		name, known = "", false
	}
	invalid := known && name == "" || len(l.reported) >= maxLiveRows && !known ||
		name != "" && report.ToolName != "" && name != report.ToolName
	for _, item := range l.state.Items {
		if item.Role == "tool" && item.ToolID == id {
			invalid = invalid || item.Error || item.HasResult && !item.Running ||
				report.ToolName != "" && report.ToolName != item.ToolName
			break
		}
	}
	m := record.Decoded
	if m != nil && !invalid && m.ToolName == "" && name != "" && decodeToolSnapshot(id, name, report.Details) == nil {
		// Resolve a missing name only from a live start or update in this
		// occurrence. An unnamed background result is usage-only: never
		// manufacture a named subscription from it.
		copy := *m
		copy.ToolName = name
		record.Decoded, m = &copy, &copy
	}
	var e driver.Event
	var ok bool
	if m != nil && len(record.Raw) <= maxLiveBytes {
		e, ok = r.displayEvent(record)
	}
	if !ok {
		if m != nil && m.ToolName == "" && !report.End && !report.Start && !l.working.KnowsToolCall(id) {
			return driver.Event{}, false
		}
		e = driver.Event{Kind: driver.StateUpdated, TurnID: r.displayTurn(), State: &driver.StateUpdate{Failed: r.failed}}
		invalid = true
	}
	if !invalid && m.ToolName != "" && len(m.ToolName) <= 4096 {
		name = m.ToolName
	}
	if report.End || invalid {
		name = ""
	}
	if known || len(l.reported) < maxLiveRows {
		maputil.Put(&l.reported, id, name)
	}
	if report.Start || invalid || len(report.Details) > pirpc.MaxToolDetails || m.Aborted ||
		m.IsError != nil && *m.IsError || !report.End && m.PartialResult != nil &&
		(m.PartialResult.IsError != nil && *m.PartialResult.IsError || m.PartialResult.ToolCallID != "" && m.PartialResult.ToolCallID != id) {
		report.Details = nil
	}
	if len(report.Details) != 0 && (e.Live == nil ||
		!slices.ContainsFunc(e.Live.Items, func(i view.Item) bool {
			return i.Role == "tool" && i.ToolID == id && i.ToolName == m.ToolName &&
				i.Running != report.End && i.HasResult && !i.Error && bytes.Equal(i.Details, report.Details)
		})) {
		report.Details = nil
	}
	e.Report = &report
	return e, true
}
