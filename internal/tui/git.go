package tui

import (
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// gitState caches the branch of the project directory, read on the daemon
// host with fs.git. A session's own SessionMeta.Git takes precedence.
type gitState struct {
	cwd     string
	status  *view.GitStatus
	version uint64
}

// requestGit asks for the project directory's branch; older replies are
// discarded by version. A daemon without fs.git leaves the branch hidden.
func (m *Model) requestGit() tea.Cmd {
	m.git.version++
	cwd := m.opts.Cwd
	if m.git.cwd != cwd {
		m.git.cwd, m.git.status = cwd, nil
		if m.dash.gitCwd == cwd && !m.dash.gitPending {
			// Returning to a project whose old worktree is still cached.
			m.dash.git, m.dash.gitReady, m.dash.gitChecked = nil, false, time.Time{}
		}
	}
	if m.dash.gitCwd == cwd && m.dash.gitPending {
		return nil // The worktree query already includes the branch.
	}
	if m.dashboardVisible() && m.cur.cwd == cwd && m.cur.draftOnly() && m.opts.Dashboard.Enabled("worktree") {
		return m.requestWorktree(cwd, worktreeHint{}, time.Now())
	}
	return m.call(request{method: proto.MethodFSGit, cwd: cwd, version: m.git.version}, proto.FSGitParams{Cwd: cwd})
}

func (m *Model) gitReady(r request, v proto.FSGitResult) {
	if r.version != m.git.version || r.cwd != m.git.cwd {
		return
	}
	m.git.status = v.Git
}

// branch returns the Git status shown in the editor footer.
func (m *Model) branch(t *tab) *view.GitStatus {
	if t.session != "" && t.ready {
		meta := &t.snapshot.Meta
		if meta.Git != nil {
			return meta.Git
		}
		if meta.Cwd != "" && meta.Cwd != m.git.cwd {
			return nil
		}
	}
	if m.git.cwd == t.cwd {
		return m.git.status
	}
	return nil
}

func needsGitLines(g *view.GitStatus) bool {
	return g != nil && g.Branch != "" && !g.LinesKnown && g.Conflicts == 0 &&
		(g.Staged > 0 || g.Modified > 0 || g.ChangedFiles > 0 || g.Truncated)
}

// Never splice counts into shared metadata or override a newer branch.
func (m *Model) footerGit(t *tab) *view.GitStatus {
	g, d := m.branch(t), &m.dash
	if m.conn == nil || d.gen != m.generation || !d.gitReady || t.cwd != d.gitCwd || d.git == nil {
		return g
	}
	if t.ready && g == nil || needsGitLines(g) && d.git.Branch == g.Branch && d.git.LinesKnown {
		return d.git
	}
	return g
}

// Keep the model hit target and the existing branch on narrow terminals.
// If both counts are nonzero, show them together or omit the pair.
func (m *Model) branchLabel(t *tab, budget, reserve int) string {
	if budget < 20 {
		return ""
	}
	g := m.footerGit(t)
	if g == nil {
		return ""
	}
	name := render.Truncate(line(g.Branch), min(24, budget/3), "…")
	room := budget - reserve - ansi.StringWidth(name) - 3 // trailing " · "
	if name == "" || room < 0 {
		return ""
	}
	label := paint(name, m.opts.Theme.Muted)
	if g.LinesKnown && g.Conflicts == 0 {
		var counts string
		if g.AddedLines > 0 {
			counts += " " + paint("+"+strconv.Itoa(g.AddedLines), m.opts.Theme.Success)
		}
		if g.DeletedLines > 0 {
			counts += " " + paint("−"+strconv.Itoa(g.DeletedLines), m.opts.Theme.Error)
		}
		if ansi.StringWidth(counts) <= room {
			label += counts
		}
	}
	return label + paint(" · ", m.opts.Theme.Muted)
}
