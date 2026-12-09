package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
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
		meta := t.meta()
		if meta.Git != nil {
			return meta.Git
		}
		if meta.Cwd != "" && meta.Cwd != m.git.cwd {
			return nil
		}
	}
	if m.git.cwd == m.opts.Cwd {
		return m.git.status
	}
	return nil
}
