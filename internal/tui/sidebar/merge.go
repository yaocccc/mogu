package sidebar

import (
	"cmp"

	"github.com/yaocccc/mogu/internal/proto"
)

// MergeLive enriches an already matched row. Keep its identity, checkout
// and delete token. Report whether to take the live display title; cleaning
// the chosen text and binding a usable handle belong to the client.
func MergeLive(row *proto.SessionSummary, live proto.SessionInfo) (useTitle bool) {
	row.LogicalID = cmp.Or(row.LogicalID, live.LogicalID)
	row.File = cmp.Or(row.File, live.File)
	row.Cwd = cmp.Or(row.Cwd, live.Cwd)
	row.ProjectCwd = cmp.Or(row.ProjectCwd, live.ProjectCwd)
	row.NativeDelete = row.NativeDelete || live.NativeDelete
	row.DeleteAll = cmp.Or(row.DeleteAll, live.DeleteAll)
	row.Modified = max(row.Modified, live.Modified)
	row.LastUserAt = max(row.LastUserAt, live.LastUserAt)
	if row.Title == "" || row.IndexName == "" && live.IndexName != "" {
		row.IndexName, row.NativeName, row.Title = live.IndexName, live.NativeName, live.Title
		return true
	}
	return false
}

// MergeHistory gives a published row precedence, including its management
// permissions. Fill gaps in identity and project data and keep newer clocks.
// An indexed history title supersedes a non-indexed live label.
func MergeHistory(row *proto.SessionSummary, history proto.SessionSummary) (useTitle bool) {
	useTitle = row.IndexName == "" && history.IndexName != ""
	history.LogicalID = cmp.Or(history.LogicalID, row.LogicalID)
	history.File = cmp.Or(history.File, row.File)
	history.ProjectCwd = cmp.Or(history.ProjectCwd, row.ProjectCwd)
	history.Cwd = cmp.Or(history.Cwd, row.Cwd)
	history.Modified = max(history.Modified, row.Modified)
	history.LastUserAt = max(history.LastUserAt, row.LastUserAt)
	*row = history
	return useTitle
}
