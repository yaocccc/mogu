package session

import (
	"fmt"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestThreadRowsRecentFamiliesAndLegacy(t *testing.T) {
	list := []Summary{
		{ID: "child", Path: "/child", ParentSession: "/parent", Modified: 30},
		{ID: "other", Path: "/other", Modified: 20},
		{ID: "parent", Path: "/parent", Modified: 1},
		{ID: "old", Path: "/old", ParentSession: "/parent", Modified: 5},
		{ID: "grand", Path: "/grand", ParentSession: "/old", Modified: 40},
	}
	want := []ThreadRow{{Index: 2}, {Index: 3, Depth: 1}, {Index: 4, Depth: 2}, {Depth: 1}, {Index: 1}}
	if got := ThreadRows(list); !slices.Equal(got, want) {
		t.Fatalf("rows: %v", got)
	}
	require.That(t, list[0].ID == "child", "mutated input")
	if got := ThreadRows(list[:1]); !slices.Equal(got, []ThreadRow{{}}) {
		t.Fatalf("missing parent: %v", got)
	}
}
func TestThreadRowsMalformedAndDeep(t *testing.T) {
	list := []Summary{
		{ID: "a", Path: "/a", ParentSession: "/b"}, {ID: "b", Path: "/b", ParentSession: "/a"},
		{ID: "self", Path: "/self", ParentSession: "/self"},
		{ID: "dup", Path: "/dup"}, {ID: "other", Path: "/dup"},
		{ID: "c", Path: "/c", ParentSession: "/dup"},
		{ID: "d", Path: "/d", ParentSession: "/a", Fork: &ForkProvenance{SourceID: "wrong"}},
		{ID: "a", Path: "/another"},
	}
	rows := ThreadRows(list)
	seen := map[int]bool{}
	for _, r := range rows {
		require.That(t, !seen[r.Index], "duplicate row")
		seen[r.Index] = true
		require.Thatf(t, r.Index < 2 || r.Depth == 0, "invalid edge: %v", r)
	}
	require.That(t, len(rows) == len(list), "lost entries")
	deep := make([]Summary, 5000)
	for i := range deep {
		deep[i] = Summary{ID: fmt.Sprint(i), Path: fmt.Sprintf("/%d", i)}
		if i > 0 {
			deep[i].ParentSession = deep[i-1].Path
		}
	}
	rows = ThreadRows(deep)
	require.That(t, len(rows) == len(deep) && rows[len(rows)-1].Depth == len(deep)-1, "deep chain lost")
	require.That(t, ThreadPrefix(0) == "" && ThreadPrefix(1) == "↳ " && ThreadPrefix(5000) == "      ↳ ", "unbounded prefix")
}
