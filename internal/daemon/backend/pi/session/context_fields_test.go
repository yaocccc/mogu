package session

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestContextFieldsCaptureBudget(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"type":"compaction","id":"c","parentId":"s","firstKeptEntryId":"s","systemMessage":{},"targetId":"s","replacement":null,"content":"text"}`)
	var checkpoint entry
	require.NoError(t, json.Unmarshal(raw, &checkpoint))
	require.That(t, checkpoint.Fields == nil, "ordinary span decode captured replay data")

	// Leave one line or one record available without constructing a large file.
	for _, budget := range []contextBudget{{bytes: contextByteLimit - len(raw)}, {entries: contextEntryLimit - 1}} {
		side := checkpoint
		budget.capture(&side, raw)
		require.That(t, side.Fields != nil && string(side.Fields.SystemMessage) == "{}")
		active := checkpoint
		budget.capture(&active, raw)
		require.That(t, active.Fields == nil, "sibling capture did not count against the budget")
	}

	budget := contextBudget{bytes: contextByteLimit - len(raw) + 1}
	budget.capture(&checkpoint, raw)
	require.That(t, checkpoint.Fields == nil && budget.entries == 0, "oversized line was captured")
}
