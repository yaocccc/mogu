package session

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestContextFieldsCaptureBudget(t *testing.T) {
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
	entries := []entry{
		{Type: "message", ID: "u", Message: json.RawMessage(`{"role":"user","content":"keep"}`)},
		{Type: "message", ID: "s", ParentID: new("u"), Message: json.RawMessage(`{"role":"system","toolsAdded":[{"name":"old","description":"Stale"}]}`)},
		checkpoint,
	}
	side, err := snapshotFromEntries(entries, "s", true)
	require.NoError(t, err)
	require.That(t, side.context != nil && len(side.context.Tools) == 1)
	active, err := snapshotFromEntries(entries, "c", true)
	require.NoError(t, err)
	var s State
	s.loadParsedEntries(active)
	require.That(t, !active.replayOK && active.context == nil && s.Items[0].Text == "keep")
}

func TestAmbiguousContextFieldsDoNotReplaceHistory(t *testing.T) {
	const user = `{"type":"message","id":"u","message":{"role":"user","content":"keep"}}`
	const checkpoint = `{"type":"compaction","id":"c","parentId":"u","firstKeptEntryId":"u","systemMessage":{"role":"system","sections":{"skills":"old"}}}`
	raw := json.RawMessage(`{"entries":[` + user + `,` + checkpoint + `],"entries":[` + user + `,{"type":"compaction","id":"c","parentId":"u"}]}`)
	parsed, err := parsedSnapshot(raw, "")
	require.NoError(t, err)
	var s State
	s.loadParsedEntries(parsed)
	require.That(t, parsed.context == nil && s.Items[0].Text == "keep")
}
