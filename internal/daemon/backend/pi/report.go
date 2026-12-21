package pi

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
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

// LiveEvent checks field types, but encoding/json treats null as an absent
// string or flag. Check only the report envelope, never plugin-owned details.
type reportField struct{}

func (*reportField) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return errors.New("null Pi tool report field")
	}
	return nil
}

func invalidReportFields(raw json.RawMessage) bool {
	if !bytes.Contains(raw, []byte("null")) {
		return false
	}
	var v struct {
		ToolName, ParentToolCallID, Aborted, IsError reportField
		PartialResult, Result                        struct{ ToolCallID, IsError reportField }
	}
	return json.Unmarshal(raw, &v) != nil
}

// Only an unnamed gap can borrow a confirmed name. Decode the envelope
// without the partial, distinguishing absent fields from invalid JSON nulls.
func recoverablePartial(raw json.RawMessage) bool {
	var v struct {
		session.LiveEvent
		ParentToolCallID                          reportField
		ToolName, Aborted, IsError, PartialResult json.RawMessage
	}
	if len(raw) > maxLiveBytes || json.Unmarshal(raw, &v) != nil || v.Type != "tool_execution_update" ||
		len(v.ToolName) != 0 || len(v.Aborted) != 0 && string(v.Aborted) != "false" ||
		len(v.IsError) != 0 && string(v.IsError) != "false" {
		return false
	}
	p := v.PartialResult
	if len(p) == 0 || string(p) == "null" {
		return false
	}
	// A non-object cannot carry result fields. Never overlook a malformed
	// flag or conflicting call ID in a nonempty object.
	return p[0] != '{' || len(bytes.TrimSpace(p[1:len(p)-1])) == 0
}

func (r *runEvents) toolOccurrence(record session.ActorRecord, report driver.ToolReport) (driver.Event, bool) {
	id := report.ToolID
	if id == "" || len(id) > 4096 {
		return driver.Event{}, false
	}
	l := &r.live
	prior, retained := l.reported[id]
	name, known := prior.name, retained
	if report.Start {
		name, known = "", false
	} else if prior.ended {
		// Revoke stale recording access without projecting or charging a
		// second result for the same top-level execution.
		return driver.Event{Kind: driver.StateUpdated, TurnID: r.displayTurn(), State: &driver.StateUpdate{Failed: r.failed},
			Report: &driver.ToolReport{ToolID: id, End: true}}, true
	}
	invalid := known && name == "" || len(l.reported) >= maxLiveRows && !known ||
		name != "" && report.ToolName != "" && name != report.ToolName
	var previous *view.Item
	for i := range l.state.Items {
		item := &l.state.Items[i]
		if item.Role == "tool" && item.ToolID == id {
			invalid = invalid || previous != nil || item.Error || item.HasResult && !item.Running ||
				report.ToolName != "" && report.ToolName != item.ToolName
			previous = item
		}
	}
	gap := !report.Start && !report.End && report.ToolName == "" && len(report.Details) == 0
	recoverable := gap && !invalid && name != "" && previous != nil && previous.ToolName == name &&
		previous.Running && previous.HasResult && recoverablePartial(record.Raw)
	m := record.Decoded
	if m != nil && !invalid && m.ToolName == "" && name != "" {
		// Resolve missing names only within a confirmed live occurrence.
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
		if m == nil && recoverable {
			// Revoke now, without learning a name or projecting stale details.
			e.Report = &driver.ToolReport{ToolID: id}
			return e, true
		}
		invalid = true
	}
	invalid = invalid || gap && !recoverable || len(report.Details) > pirpc.MaxToolDetails ||
		m.Aborted || m.IsError != nil && *m.IsError || invalidReportFields(record.Raw)
	if !invalid && !report.End && m.PartialResult != nil {
		p := m.PartialResult
		invalid = p.IsError != nil && *p.IsError || p.ToolCallID != "" && p.ToolCallID != id
	}
	if !invalid && m.ToolName != "" && len(m.ToolName) <= 4096 {
		name = m.ToolName
	}
	if report.End || invalid {
		name = ""
	}
	if retained || len(l.reported) < maxLiveRows {
		// Malformed events can revoke a recording, but cannot start or
		// finish an execution. Usage may belong to a different result ID.
		prior.name = name
		if ok {
			prior.ended = report.End
			prior.otherID = report.End && m.Result != nil && m.Result.ToolCallID != "" && m.Result.ToolCallID != id
		}
		maputil.Put(&l.reported, id, prior)
	}
	if invalid {
		// An invalid occurrence closes recording authority, not just the
		// current grant. Never let it look like a recoverable unnamed gap.
		report = driver.ToolReport{ToolID: id, Start: report.Start, End: !report.Start}
	} else if report.Start {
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
