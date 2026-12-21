package session

import (
	"encoding/json"
	"errors"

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

// get_entries already decoded the history. Only revisit bounded envelopes
// containing replay candidates; skip ordinary bodies without decoding them
// again. A fixed array bounds the targets even for duplicate entries keys.
func captureSnapshotFields(raw []byte, entries []entry) {
	if len(raw) > contextByteLimit || len(entries) > contextEntryLimit {
		return
	}
	needed := false
	for i := range entries {
		if entries[i].needsContextFields() {
			needed = true
			break
		}
	}
	if !needed {
		return
	}
	var targets struct {
		Entries [contextEntryLimit]contextTarget
	}
	for i := range entries {
		targets.Entries[i].entry = &entries[i]
	}
	if json.Unmarshal(raw, &targets) != nil {
		// Ambiguous or incomplete optional data cannot invalidate history.
		for i := range entries {
			entries[i].Fields = nil
		}
	}
}

type contextTarget struct{ entry *entry }

func (t *contextTarget) UnmarshalJSON(raw []byte) error {
	e := t.entry
	if e == nil {
		return errors.New("ambiguous context entry")
	}
	t.entry = nil // A second entries array must not merge checkpoints.
	if !e.needsContextFields() {
		return nil
	}
	e.Fields = new(native.Fields)
	return json.Unmarshal(raw, e.Fields)
}
