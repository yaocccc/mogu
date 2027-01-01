package sidebar

import (
	"cmp"
	"iter"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/proto"
)

// ProjectRoots yields (name, root) in saved order, keeping the first
// label for each absolute directory. No filesystem lookup is involved.
func ProjectRoots(projects []proto.Project) iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		seen := make(map[string]bool)
		for _, p := range projects {
			root := filepath.Clean(p.Cwd)
			if !filepath.IsAbs(root) || seen[root] {
				continue
			}
			seen[root] = true
			if !yield(p.Name, root) {
				return
			}
		}
	}
}

// GroupRoot requires an exact saved directory, not an ancestor. A recorded
// owner wins even when it was removed and the checkout is still registered.
func GroupRoot(projects []proto.Project, row proto.SessionSummary) string {
	dir := cmp.Or(row.ProjectCwd, row.Cwd)
	if !filepath.IsAbs(dir) {
		return ""
	}
	root := filepath.Clean(dir)
	for _, p := range projects {
		if filepath.Clean(p.Cwd) == root {
			return root
		}
	}
	return ""
}
