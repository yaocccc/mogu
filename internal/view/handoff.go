package view

import "encoding/json"

// SegmentDetails is produced by the daemon, not by the native transcript.
// Only the leading user or history_gap block of a handoff carries it. Tool
// details retain their original format and are never interpreted as a handoff.
type SegmentDetails struct {
	Handoff *HandoffSummary `json:"handoff,omitempty"`
}

type HandoffSummary struct {
	Status   string        `json:"status"`           // complete (this delta), excerpted, or unverified
	Target   string        `json:"target,omitempty"` // first or reused in this logical history
	Included *RangeSummary `json:"included,omitempty"`
	Omitted  *RangeSummary `json:"omitted,omitempty"`
}

type RangeSummary struct {
	Records uint64      `json:"records"`
	Ranges  [][2]uint64 `json:"ranges"`         // up to three inclusive logical sequence ranges
	More    int         `json:"more,omitempty"` // number of remaining ranges, not records
}

func (i Item) HandoffSummary() *HandoffSummary {
	if i.SegmentID == "" || (i.Role != "user" && i.Role != "history_gap") || len(i.Details) == 0 {
		return nil
	}
	var d SegmentDetails
	if json.Unmarshal(i.Details, &d) != nil {
		return nil
	}
	return d.Handoff
}
