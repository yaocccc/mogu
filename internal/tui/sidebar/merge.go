package sidebar

import (
	"cmp"

	"github.com/yaocccc/mogu/internal/proto"
)

// MergeLive fills gaps in an already matched row. The caller binds the
// live handle separately and sanitizes the live title if it wins.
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

// MergeHistory takes the published metadata (including delete permissions)
// but keeps missing identity and project fields and the newer timestamps.
// Only an indexed history title displaces an unindexed display label.
func MergeHistory(row *proto.SessionSummary, history proto.SessionSummary) (useTitle bool) {
	useTitle = row.IndexName == "" && history.IndexName != ""
	history.LogicalID = cmp.Or(history.LogicalID, row.LogicalID)
	history.File = cmp.Or(history.File, row.File)
	history.Cwd = cmp.Or(history.Cwd, row.Cwd)
	history.ProjectCwd = cmp.Or(history.ProjectCwd, row.ProjectCwd)
	history.Modified = max(history.Modified, row.Modified)
	history.LastUserAt = max(history.LastUserAt, row.LastUserAt)
	*row = history
	return useTitle
}
