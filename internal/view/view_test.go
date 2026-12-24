package view

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestItemFreezeSnapshotAndMaterialize(t *testing.T) {
	it := Item{
		ID:        "t1",
		Role:      "tool",
		Arguments: json.RawMessage(`{"path":"a.go"}`),
		Details:   json.RawMessage(`{"lines":42}`),
	}
	it.Freeze()
	args, details := it.LayoutJSONKeys("", "")
	require.That(t, args == `{"path":"a.go"}` && details == `{"lines":42}`, args, details)

	snap := it.LayoutSnapshot()
	require.That(t, snap.Arguments == nil && snap.Details == nil, "frozen snapshot retained raw slices")
	it.Arguments[0] = 'x'
	it.Details[0] = 'y'
	thawed := snap.MaterializeLayoutJSON()
	require.That(t, string(thawed.Arguments) == `{"path":"a.go"}` && string(thawed.Details) == `{"lines":42}`, string(thawed.Arguments), string(thawed.Details))

	var empty Item
	empty.Freeze()
	a, d := empty.LayoutJSONKeys("prevA", "prevD")
	require.That(t, a == "" && d == "", a, d)
	emptySnap := empty.LayoutSnapshot().MaterializeLayoutJSON()
	require.That(t, emptySnap.Arguments == nil && emptySnap.Details == nil, "empty item mutated")
}
