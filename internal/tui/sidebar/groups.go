package sidebar

import (
	"cmp"
	"path/filepath"
	"slices"

	"github.com/yaocccc/mogu/internal/proto"
)

// Group identifies a saved directory on one daemon. An empty root is the
// unassigned bucket, not the filesystem root.
type Group struct {
	Key, Name, Root string
	Expanded        bool
}

func groupKey(host, root string) string { return host + "\x00" + root }

// BelongsTo rechecks a group target after a possible workspace change.
func (g Group) BelongsTo(host string) bool { return g.Key == groupKey(host, g.Root) }

// Groups preserves saved order and the first label for each directory.
// The caller decides whether the unassigned group has anything to show.
func Groups(host string, projects []proto.Project, expanded []string, unassigned string) []Group {
	seen := make(map[string]bool)
	groups := make([]Group, 0, len(projects)+1)
	add := func(name, root string) {
		key := groupKey(host, root)
		groups = append(groups, Group{key, name, root, slices.Contains(expanded, key)})
	}
	for _, project := range projects {
		root := filepath.Clean(project.Cwd)
		if filepath.IsAbs(root) && !seen[root] {
			seen[root] = true
			add(project.Name, root)
		}
	}
	add(unassigned, "")
	return groups
}

// GroupRoot is exact, unlike the ancestor match used for a project label.
// A recorded owner wins even if it has since been removed and the checkout
// is itself a registered project.
func GroupRoot(projects []proto.Project, row proto.SessionSummary) string {
	dir := cmp.Or(row.ProjectCwd, row.Cwd)
	if filepath.IsAbs(dir) {
		root := filepath.Clean(dir)
		for _, p := range projects {
			if filepath.Clean(p.Cwd) == root {
				return root
			}
		}
	}
	return ""
}
