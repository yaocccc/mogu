package tui

import (
	"cmp"
	"path/filepath"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

const actCreate = "create"

// requestPreview refreshes models.preview for new sessions in cwd.
func (m *Model) requestPreview(cwd string) tea.Cmd {
	if cwd == "" {
		return nil
	}
	return m.call(request{method: proto.MethodModelsPreview, cwd: cwd}, proto.ModelsPreviewParams{Cwd: cwd})
}

// fetchPreview asks for the tab's preview and runs action when it arrives.
func (m *Model) fetchPreview(t *tab) tea.Cmd {
	r := request{method: proto.MethodModelsPreview, tab: t.id, action: actFooter}
	p := proto.ModelsPreviewParams{Cwd: t.cwd}
	r.cwd = t.cwd
	return m.call(r, p)
}

func (m *Model) previewReady(r request, v proto.ModelsPreviewResult) tea.Cmd {
	var t *tab
	if r.tab != 0 {
		t = m.byID(r.tab)
	}
	var cursorRoute string
	if t != nil && r.action == actFooter {
		t.footer.previewing = false
		// The draft panel stays interactive while its catalog refreshes.
		if t.footer.pinned {
			opts, _, _ := m.routeOptions(t)
			if i := t.footer.cursor; i >= 0 && i < len(opts) && !opts[i].selected {
				cursorRoute = opts[i].route
			}
		}
	}
	m.previews[r.cwd] = &v
	if t == nil || r.action == "" || t != m.cur {
		return nil
	}
	if t.footer.pinned {
		m.focusFooterRoute(t, cursorRoute)
	}
	return nil
}

// Prefer the selected route, falling back to the actual session metadata.
func (m *Model) shownSettings(t *tab) (view.ModelInfo, string) {
	if r, level := m.selectedRoute(t); r.RouteID != "" {
		return routeModel(r), level
	}
	return t.meta().Model, t.meta().Thinking
}

// create turns a draft into a session on its first send. If the draft targets
// a new worktree, Phase 1 creates it first via fs.gitWorktreeAdd, then Phase 2
// runs session.new -> subscribe -> submit.
func (m *Model) create(t *tab, draft string) tea.Cmd {
	// Retry starts a new attempt; the previous receipt no longer applies.
	t.pendingCreation = nil
	if m.toast.creationTab == t.id {
		m.toast = toast{}
	}
	if t.unlisted() {
		t.order = m.newOrder()
	}
	t.creating, t.explicit = true, true
	if wt := t.worktree; wt != nil && wt.mode == "create" {
		t.creatingWorktree = true
		projectCwd := cmp.Or(t.draftProjectCwd(), m.opts.Cwd)
		return m.call(request{
			method: proto.MethodFSGitWorktreeAdd,
			tab:    t.id,
			cwd:    projectCwd,
			draft:  draft,
			action: actCreate,
		}, proto.FSGitWorktreeAddParams{Cwd: projectCwd, Branch: wt.branch, Base: wt.base})
	}
	return m.createSession(t, draft)
}

func (m *Model) createSession(t *tab, draft string) tea.Cmd {
	r, level := m.selectedRoute(t)
	t.creationID, t.creationState = operationID(), "" // a previous receipt says nothing about this ID
	params := proto.SessionNewParams{Cwd: t.cwd, Thinking: level, RouteID: r.RouteID, CreationID: t.creationID}
	// A session in a worktree stays listed under its project.
	if proj := t.draftProjectCwd(); proj != "" && filepath.Clean(proj) != filepath.Clean(t.cwd) {
		params.Project = proj
	}
	return m.call(request{method: proto.MethodSessionNew, tab: t.id, op: t.creationID, model: r.RouteID, cwd: t.cwd, draft: draft, action: actCreate}, params)
}

// created binds the new handle and sends the waiting prompt.
func (m *Model) created(r request, t *tab, info proto.SessionInfo) tea.Cmd {
	if r.op != "" && t != nil && t.creationID != r.op {
		return nil
	}
	if t == nil || t.session != "" {
		// The tab was closed meanwhile: nobody will use the session.
		return m.stopSession(info.Session, false)
	}
	t.session, t.logicalID, t.creationID, t.creationState, t.draftThinking = info.Session, info.LogicalID, "", "", ""
	t.worktree, t.projectCwd, t.creatingWorktree = nil, "", false
	m.saveTab(t, info.Modified)
	t.draftRoute = ""
	t.cwd = cmp.Or(info.Cwd, t.cwd)
	if t.echo == nil || !t.sending {
		// Disconnected and reconnected meanwhile: just attach.
		return m.subscribe(t)
	}
	t.ready, t.subscribing = false, true
	if info.SelectedRoute == "" || info.SelectedRoute != r.model {
		t.restoreDraft(r.draft, t.echo.images)
		t.echo = nil
		t.sending = false
		t.subscribing = false
		return m.subscribe(t)
	}
	return tea.Batch(m.refreshLater(), m.call(request{method: proto.MethodSessionSubscribe, session: t.session, logicalID: info.LogicalID, tab: t.id, model: info.SelectedRoute, version: info.SelectionVersion, action: actCreate, draft: r.draft, input: t.echo}, windowSubscription(t.session)))
}
