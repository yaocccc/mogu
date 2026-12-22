package tui

import (
	"path"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
)

// Each daemon's selected project owns one immutable set of additional roots.
// Branch, HEAD and the order returned by Git are not part of a list cursor.
type projectTrees struct {
	paths                     []string
	version                   uint64
	started, git, unsupported bool
}

func treePaths(project string, list proto.WorktreesListResult) []string {
	if len(list.Worktrees) == 0 {
		return nil
	}
	// Entry zero is the project, possibly canonicalized by the daemon.
	root := path.Clean(list.Worktrees[0].Cwd)
	project = path.Clean(project)
	var paths []string
	for _, tree := range list.Worktrees[1:] {
		if !path.IsAbs(tree.Cwd) || strings.ContainsRune(tree.Cwd, 0) {
			continue
		}
		if cwd := path.Clean(tree.Cwd); cwd != project && cwd != root {
			paths = append(paths, cwd)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func (t projectTrees) contains(cwd string) bool {
	_, ok := slices.BinarySearch(t.paths, path.Clean(cwd))
	return ok
}

func (t projectTrees) label(cwd string) string {
	if t.contains(cwd) {
		return line(baseName(cwd))
	}
	return ""
}

// A successful project fs.git is the startup signal. The dashboard and
// plain branch read share it; later redraws don't trigger discovery.
func (m *Model) projectGit(cwd string) tea.Cmd {
	if cwd != m.opts.Cwd || m.trees.git {
		return nil
	}
	m.trees.git = true
	if m.trees.started || m.findPopup("resume") != nil {
		return m.discoverTrees()
	}
	return nil
}

func (m *Model) discoverTrees() tea.Cmd {
	cwd := m.opts.Cwd
	if m.conn == nil || cwd == "" || m.trees.unsupported || !m.trees.git {
		return nil
	}
	m.trees.version++
	return m.call(request{method: proto.MethodWorktreesList, cwd: cwd, version: m.trees.version}, proto.WorktreesListParams{Cwd: cwd})
}

func (m *Model) discoveredTrees(r request, msg client.Message) tea.Cmd {
	if r.cwd != m.opts.Cwd || r.version != m.trees.version {
		return nil
	}
	if msg.Error != nil {
		m.trees.unsupported = msg.Error.Code == proto.CodeUnknownMethod
		return nil
	}
	list, err := decode[proto.WorktreesListResult](msg.Result)
	if err != nil || list.Worktrees == nil {
		return nil
	}
	return m.setTreeList(list)
}

func (m *Model) setTreeList(list proto.WorktreesListResult) tea.Cmd {
	m.trees.git, m.trees.unsupported = len(list.Worktrees) != 0, false
	return m.setTreePaths(treePaths(m.opts.Cwd, list))
}

func (m *Model) setTreePaths(paths []string) tea.Cmd {
	m.trees.version++ // an older automatic list cannot undo a picker or create
	if slices.Equal(paths, m.trees.paths) || len(paths) > 256 {
		return nil
	}
	return tea.Batch(m.restartRecent(paths), m.restartProjectResume())
}

func (m *Model) restartRecent(paths []string) tea.Cmd {
	// A picker may finish before startup history. Keep --continue's first
	// page project-only until the project and the open target are settled.
	reload := m.trees.started && !(m.startup && m.opts.Continue)
	m.updateSideChoices(func() {
		m.trees.paths = paths
		if reload {
			m.recent, m.recentPages = nil, recentPager{}
			if m.workspace == nil {
				m.side.historyOffset = 0
			}
		}
	})
	if reload {
		return m.loadRecent(nil, "")
	}
	return nil
}

func (m *Model) restartProjectResume() tea.Cmd {
	if p := m.findPopup("resume"); p != nil && !p.scopeAll {
		return m.resumeScope(false, false)
	}
	return nil
}
