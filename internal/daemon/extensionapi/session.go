package extensionapi

import (
	"encoding/json"

	"github.com/yaocccc/mogu/internal/view"
)

type SessionEntry struct {
	Type, ID, CustomType string
	Data                 json.RawMessage
}

// CompactionMetrics describe content estimates, not billed usage.
type CompactionMetrics = view.CompactionMetrics

// SessionSnapshot contains annotations for one validated branch only.
type SessionSnapshot interface {
	Compaction(string) *CompactionMetrics
}

// SessionProjection receives native metadata, never the host's State or
// mutable transcript. The host copies any data it retains for display.
type SessionProjection interface {
	NewSnapshot([]SessionEntry) SessionSnapshot
	HideMessage(role, customType string) bool
}
