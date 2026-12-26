package proto

import (
	"errors"
	"runtime"
	"testing"
	"weak"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func items(ids ...string) []view.Item {
	out := make([]view.Item, len(ids))
	for i, id := range ids {
		out[i] = view.Item{ID: id, Role: "assistant", Text: id}
	}
	return out
}

func TestApplyReplacesTailThenAppendsDeltas(t *testing.T) {
	t.Parallel()
	s := Snapshot{Revision: 4, Items: items("a", "b", "c")}
	earlier := s.Items
	meta := SessionMeta{Busy: true}
	err := s.Apply(Patch{
		Revision: 5,
		Meta:     &meta,
		Items:    &ItemsPatch{Start: 1, Items: items("x", "y", "z")},
		Deltas:   []ItemDelta{{Index: 0, ID: "a", Text: "+"}, {Index: 3, ID: "z", Thinking: "t"}},
	})
	require.NoError(t, err)
	require.Thatf(t, s.Revision == 5 && s.Meta.Busy && len(s.Items) == 4, "unexpected snapshot: %+v", s)
	require.Thatf(t, s.Items[0].Text == "a+" && s.Items[1].ID == "x" && s.Items[3].Thinking == "t", "unexpected items: %+v", s.Items)
	require.Thatf(t, earlier[0].Text == "a" && earlier[1].ID == "b", "patch wrote through a previous copy's backing array: %+v", earlier)
}

func TestApplyTruncates(t *testing.T) {
	t.Parallel()
	s := Snapshot{Items: items("a", "b")}
	require.NoError(t, s.Apply(Patch{Revision: 1, Items: &ItemsPatch{Start: 0}}))
	require.Thatf(t, len(s.Items) == 0, "items not truncated: %+v", s.Items)
}

func TestApplyTruncationReleasesRemovedItems(t *testing.T) {
	t.Parallel()
	for start := range 2 {
		payload := new([1 << 16]byte)
		released := weak.Make(payload)
		s := Snapshot{Items: items("a", "b")}
		s.Items[1].Details = payload[:]
		payload = nil
		require.NoError(t, s.Apply(Patch{Revision: 1, Items: &ItemsPatch{Start: start}}))
		for range 3 {
			runtime.GC()
		}
		require.Thatf(t, released.Value() == nil, "start %d: truncated item is still reachable through the snapshot's backing array", start)
		require.Thatf(t, len(s.Items) == start && (start == 0 || s.Items[0].ID == "a"), "start %d: unexpected items: %+v", start, s.Items)
		runtime.KeepAlive(s.Items)
	}
}

func TestApplyTruncationKeepsEarlierCopy(t *testing.T) {
	t.Parallel()
	s := Snapshot{Items: items("a", "b", "c")}
	earlier := s.Items
	require.NoError(t, s.Apply(Patch{Revision: 1, Items: &ItemsPatch{Start: 1}}))
	require.NoError(t, s.Apply(Patch{Revision: 2, Items: &ItemsPatch{Start: 1, Items: items("x")}, Deltas: []ItemDelta{{Index: 1, ID: "x", Text: "+"}}}))
	require.Thatf(t, len(s.Items) == 2 && s.Items[1].Text == "x+", "unexpected items: %+v", s.Items)
	require.Thatf(t, earlier[1].ID == "b" && earlier[2].ID == "c" && earlier[1].Details == nil, "truncation rewrote a previous copy: %+v", earlier)
}

func TestApplyRejectsWithoutMutation(t *testing.T) {
	t.Parallel()
	for name, p := range map[string]Patch{
		"gap":       {Revision: 3},
		"stale":     {Revision: 1},
		"start":     {Revision: 2, Items: &ItemsPatch{Start: 3}},
		"index":     {Revision: 2, Deltas: []ItemDelta{{Index: 2, ID: "c"}}},
		"wrong id":  {Revision: 2, Deltas: []ItemDelta{{Index: 1, ID: "a", Text: "!"}}},
		"truncated": {Revision: 2, Items: &ItemsPatch{Start: 1}, Deltas: []ItemDelta{{Index: 1, ID: "b"}}},
	} {
		s := Snapshot{Revision: 1, Items: items("a", "b")}
		err := s.Apply(p)
		require.Thatf(t, errors.Is(err, ErrResync), "%s: got %v, want ErrResync", name, err)
		require.Thatf(t, s.Revision == 1 && len(s.Items) == 2 && s.Items[1].Text == "b", "%s: snapshot mutated: %+v", name, s)
	}
}

func TestApplyDeltaOnlyPreservesEarlierCopy(t *testing.T) {
	t.Parallel()
	s := Snapshot{Revision: 1, Items: items("a", "b")}
	earlier := s.Items
	require.NoError(t, s.Apply(Patch{
		Revision: 2,
		Deltas:   []ItemDelta{{Index: 1, ID: "b", Text: "+text", Thinking: "+think"}},
	}))
	require.Thatf(t, s.Items[1].Text == "b+text" && s.Items[1].Thinking == "+think", "delta not applied: %+v", s.Items)
	require.Thatf(t, earlier[1].Text == "b" && earlier[1].Thinking == "", "delta mutated earlier snapshot copy: %+v", earlier)
}
