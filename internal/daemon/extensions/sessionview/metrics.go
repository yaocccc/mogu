package sessionview

import (
	"encoding/json"

	"github.com/yaocccc/mogu/internal/daemon/extensionapi"
)

// Optional compaction metrics are projected for display only; they describe
// estimated content, not billed provider usage.
const MetricsEntryType = "sol-pi-online-context-metrics-v1"

func MetricsFromEntry(entryType, customType string, raw json.RawMessage) (string, *extensionapi.CompactionMetrics) {
	if entryType != "custom" || customType != MetricsEntryType {
		return "", nil
	}
	var data struct {
		Version      int    `json:"version"`
		CompactionID string `json:"compactionId"`
		Estimated    bool   `json:"estimated"`
		BeforeTokens *int   `json:"beforeTokens"`
		AfterTokens  *int   `json:"afterTokens"`
	}
	if json.Unmarshal(raw, &data) != nil || data.Version != 1 || data.CompactionID == "" || !data.Estimated ||
		data.BeforeTokens == nil || data.AfterTokens == nil || *data.BeforeTokens < 0 || *data.AfterTokens < 0 {
		return "", nil
	}
	return data.CompactionID, &extensionapi.CompactionMetrics{BeforeTokens: *data.BeforeTokens, AfterTokens: *data.AfterTokens}
}
