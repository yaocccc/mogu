package sidebar

import (
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
)

func TestMergeLive(t *testing.T) {
	row := proto.SessionSummary{Cwd: "/checkout", Title: "Native", DeleteAll: "current", Modified: 20}
	live := proto.SessionInfo{
		LogicalID: "id", Session: "handle", File: "/file", Cwd: "/old", ProjectCwd: "/owner",
		Title: "Named", IndexName: "Named", Modified: 10, LastUserAt: 8,
		NativeDelete: true, DeleteAll: "other",
	}
	if !MergeLive(&row, live) {
		t.Fatal("indexed live title did not supersede the native label")
	}
	want := proto.SessionSummary{
		LogicalID: "id", File: "/file", Cwd: "/checkout", ProjectCwd: "/owner",
		Title: "Named", IndexName: "Named", Modified: 20, LastUserAt: 8,
		NativeDelete: true, DeleteAll: "current",
	}
	if row != want {
		t.Fatalf("merged live row: %+v", row)
	}
	live.Title, live.IndexName, live.LastUserAt = "Older", "", 4
	if MergeLive(&row, live) || row != want {
		t.Fatalf("replaced indexed label or newer activity: %+v", row)
	}
}

func TestMergeHistory(t *testing.T) {
	live := proto.SessionSummary{
		LogicalID: "id", File: "/file", Cwd: "/checkout", ProjectCwd: "/old", Title: "Live",
		Modified: 20, LastUserAt: 5, NativeDelete: true, DeleteAll: "stale",
	}
	history := proto.SessionSummary{
		File: "/file", ProjectCwd: "/saved", Title: "Saved", IndexName: "Saved",
		Modified: 10, LastUserAt: 8, ParentLogicalID: "p",
	}
	row := live
	if !MergeHistory(&row, history) {
		t.Fatal("missing indexed title")
	}
	want := history
	want.LogicalID, want.Cwd, want.Modified = "id", "/checkout", 20
	if row != want {
		t.Fatalf("history precedence: %+v", row)
	}
	live.IndexName = "Live"
	if MergeHistory(&live, history) || live != want {
		t.Fatalf("display precedence changed the published metadata: %+v", live)
	}
}
