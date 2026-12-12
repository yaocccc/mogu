package daemon

import (
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
)

// handoffRecord retains sequence positions for omissions, but only carries
// text into the plan when the backend explicitly approved its disclosure.
func handoffRecord(export driver.HandoffExport, key driver.NativeKey, source string, seq int64, r driver.Record) (handoff.Record, error) {
	record := handoff.Record{Seq: seq, Role: r.Role, Source: source}
	var reason error
	if policy, ok := export.(interface {
		ExportRecordReason(driver.NativeKey, driver.Record) (bool, bool, error)
	}); ok {
		record.PublicText, record.Required, reason = policy.ExportRecordReason(key, r)
	} else {
		record.PublicText, record.Required = export.ExportRecord(key, r)
	}
	if record.PublicText && reason == nil {
		record.Text = r.Text
		return record, nil
	}
	if !record.PublicText && (seq > 1 || r.Role == "assistant") && !record.Required && (reason == nil || record.CanOmitPrivateText(reason)) {
		return record, nil
	}
	record.PublicText, record.Required = false, true
	if reason == nil {
		reason = handoff.ErrEvidence
	}
	return record, reason
}
