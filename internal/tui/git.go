package tui

import (
	"cmp"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// gitState caches the branch of the draft or project directory, read on the daemon
// host with fs.git. A session's own SessionMeta.Git takes precedence.
type gitState struct {
	lines   gitLineState
	cwd     string
	status  *view.GitStatus
	version uint64
}

// requestGit asks for the preview directory's branch; older replies are
// discarded by version. A daemon without fs.git leaves the branch hidden.
func (m *Model) requestGit() tea.Cmd {
	m.git.version++
	cwd := m.previewCwd()
	if m.git.cwd != cwd {
		m.git.cwd, m.git.status = cwd, nil
		if m.git.lines.cwd == cwd && !m.git.lines.pending {
			// Returning to a project whose old worktree is still cached.
			m.git.lines.status, m.git.lines.checked = nil, time.Time{}
		}
	}
	if m.git.lines.cwd == cwd && m.git.lines.pending {
		return nil // The worktree query already includes the branch.
	}
	return m.call(request{method: proto.MethodFSGit, cwd: cwd, version: m.git.version}, proto.FSGitParams{Cwd: cwd})
}

func (m *Model) gitReady(r request, v proto.FSGitResult) {
	if r.version != m.git.version || r.cwd != m.git.cwd {
		return
	}
	m.git.status = v.Git
}

// branch returns the Git status shown in the message header.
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
func (m *Model) headerGit(t *tab) *view.GitStatus {
	g, d := m.branch(t), &m.git.lines
	if m.conn == nil || d.gen != m.generation || t.cwd != d.cwd || d.status == nil {
		return g
	}
	if t.ready && g == nil || needsGitLines(g) && d.status.Branch == g.Branch && d.status.LinesKnown {
		return d.status
	}
	return g
}

// If both counts are nonzero, show them together or omit the pair.
func (m *Model) branchLabel(t *tab, budget int) string {
	const prefix = " "
	room := budget - ansi.StringWidth(prefix)
	g := m.headerGit(t)
	if g == nil || room < 1 {
		return ""
	}
	name := render.Truncate(line(g.Branch), min(24, room), "…")
	if name == "" {
		return ""
	}
	room -= ansi.StringWidth(name)
	label := paint(prefix+name, cmp.Or(m.opts.Theme.Dim, m.opts.Theme.Muted))
	if g.LinesKnown && g.Conflicts == 0 {
		var counts string
		if g.AddedLines > 0 {
			counts = paint("+"+strconv.Itoa(g.AddedLines), m.opts.Theme.Success)
		}
		if g.DeletedLines > 0 {
			counts += paint("-"+strconv.Itoa(g.DeletedLines), m.opts.Theme.Error)
		}
		if counts != "" && 1+ansi.StringWidth(counts) <= room {
			label += " " + counts
		}
	}
	return label
}

const (
	actHeaderGit = "header-git"
	// Throttle fs.git line totals for the message header.
	worktreeEvery = 5 * time.Second
)

// Worktree line totals for the message header.
type gitLineState struct {
	gen     uint64
	cwd     string
	hint    worktreeHint
	wake    bool
	status  *view.GitStatus
	pending bool
	checked time.Time
	version uint64
}

func (m *Model) ensureHeaderGit() tea.Cmd {
	d := &m.git.lines
	if d.gen != m.generation {
		*d = gitLineState{gen: m.generation, version: d.version + 1}
		m.git.status = nil
	}
	if m.conn == nil {
		return nil
	}
	if t := m.cur; t != nil && m.height >= 8 && !m.lay.fullSide {
		if g := m.branch(t); needsGitLines(g) {
			var hint worktreeHint
			if t.ready {
				hint = worktreeHint{g.Branch, g.Staged, g.Modified, t.snapshot.Meta.Busy}
			}
			return m.requestWorktree(t.cwd, hint, time.Now())
		}
		d.hint = worktreeHint{}
	}
	return nil
}

type worktreeHint struct {
	branch           string
	staged, modified int
	busy             bool
}

// A wake only prompts Update to reconcile the currently visible tab.
// It carries no request or data from the previous checkout.
type worktreeWake struct{}

func (m *Model) requestWorktree(cwd string, hint worktreeHint, now time.Time) tea.Cmd {
	d := &m.git.lines
	if cwd != d.cwd || hint.branch != "" && hint.branch != d.hint.branch && (d.status == nil || d.status.Branch != hint.branch) {
		d.cwd, d.status, d.pending, d.checked = cwd, nil, false, time.Time{}
	}
	changed := d.hint != hint
	d.hint = hint
	if delay := worktreeEvery - now.Sub(d.checked); delay > 0 {
		// A short turn can finish inside the cache window. Check once
		// after expiry even if there are no more keystrokes or UI ticks.
		if changed && hint.branch != "" && !hint.busy && !d.wake {
			d.wake = true
			return tea.Tick(delay, func(time.Time) tea.Msg { return worktreeWake{} })
		}
		return nil
	}
	if d.pending {
		return nil
	}
	d.pending, d.checked, d.wake = true, now, false
	d.version++
	return m.call(request{method: proto.MethodFSGit, action: actHeaderGit, cwd: cwd, version: d.version}, proto.FSGitParams{Cwd: cwd, WithLines: true})
}

func (m *Model) worktreeReady(r request, g *view.GitStatus) {
	d := &m.git.lines
	if r.version != d.version || r.cwd != d.cwd {
		return
	}
	d.status, d.pending = g, false
	if r.cwd == m.previewCwd() {
		// Keep the project branch when the detailed query replaces a plain
		// one. Only the active worktree cache owns the line totals.
		m.git.version++
		m.git.cwd, m.git.status = r.cwd, nil
		if g != nil {
			status := *g
			status.LinesKnown, status.AddedLines, status.DeletedLines = false, 0, 0
			m.git.status = &status
		}
	}
}
