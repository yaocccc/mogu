package proto

import (
	"errors"
	"reflect"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestWindowRejectsToolSummaryDelta(t *testing.T) {
	t.Parallel()
	s := Snapshot{Revision: 1, Items: []view.Item{{ID: "tool", ToolSummary: true, Text: "preview"}}}
	p := Patch{Revision: 2, Deltas: []ItemDelta{{ID: "tool", Text: "more"}}}
	require.That(t, errors.Is(s.Apply(p), ErrResync) && s.Revision == 1 && s.Items[0].Text == "preview", "appended to a tool preview")
}

func TestWindowPatchGlobalIndices(t *testing.T) {
	t.Parallel()
	s := Snapshot{Revision: 1, ItemBase: 4, Items: []view.Item{{ID: "4", Text: "old"}, {ID: "5", Text: "tail"}}}
	// A replacement may straddle and precede the visible window.
	require.NoError(t, s.Apply(Patch{Revision: 2, Items: &ItemsPatch{Start: 3, Items: []view.Item{{ID: "3"}, {ID: "new4"}}}, Deltas: []ItemDelta{{Index: 2, ID: "not loaded", Text: "ignored"}, {Index: 4, ID: "new4", Text: "kept"}}}))
	require.That(t, len(s.Items) == 1 && s.Items[0].Text == "kept" && s.ItemBase == 4, s)
	// A delta must never append to a placeholder.
	s.Items[0].DeferredBytes = 90000
	for _, p := range []Patch{
		{Revision: 3, WindowReset: true},
		{Revision: 3, Items: &ItemsPatch{Start: 2}},
		{Revision: 3, Deltas: []ItemDelta{{Index: 4, ID: "new4", Text: "bad"}}},
		{Revision: 3, Items: &ItemsPatch{Start: 5, Items: []view.Item{{ID: "x"}}}, Deltas: []ItemDelta{{Index: 5, ID: "wrong"}}},
	} {
		before := s
		before.Items = append([]view.Item(nil), s.Items...)
		err := s.Apply(p)
		require.Thatf(t, errors.Is(err, ErrResync), "accepted %v", p)
		require.That(t, reflect.DeepEqual(s, before), "partially applied rejected revision")
	}
}
