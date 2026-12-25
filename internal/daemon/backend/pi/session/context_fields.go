package session

import (
	"encoding/json"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/native"
)

const (
	contextByteLimit  = 8 << 20
	contextEntryLimit = 8192
)

// Only these entry types consult top-level replay fields. A nil Fields on
// one of them means capture was skipped, not that the fields were absent.
func (e *entry) needsContextFields() bool {
	switch e.Type {
	case "compaction", "context_edit", "custom_message":
		return true
	}
	return false
}

// JSONL buffers are reused before the active path is known. Charge the entire
// candidate line before copying any values, including on sibling branches.
type contextBudget struct {
	bytes, entries int
}

func (b *contextBudget) capture(e *entry, raw []byte) {
	if !e.needsContextFields() || b.entries >= contextEntryLimit || len(raw) > contextByteLimit-b.bytes {
		return
	}
	b.bytes += len(raw)
	b.entries++
	var fields native.Fields
	if json.Unmarshal(raw, &fields) == nil {
		e.Fields = &fields
	}
}
