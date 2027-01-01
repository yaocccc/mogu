package tui

import (
	"cmp"
	"time"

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
	var cmd tea.Cmd
	for _, tab := range m.tabs {
		if tab.cwd == r.cwd && (tab == m.cur || tab.owner.preview.BackendID != "") {
			if refresh := m.syncCommandPreview(tab); refresh != nil {
				cmd = refresh // only the focused tab initiates a request
			}
		}
	}
	if t == nil || r.action == "" || t != m.cur {
		return cmd
	}
	if r.action == actHandoff && t.handoffVersion == r.version {
		return tea.Batch(cmd, m.showHandoffPicker(t, v.Routes))
	}
	if t.footer.pinned {
		m.focusFooterRoute(t, cursorRoute)
	}
	return cmd
}

// Prefer the selected route, falling back to the actual session metadata.
func (m *Model) shownSettings(t *tab) (view.ModelInfo, string) {
	if r, level := m.nextRoute(t); r.Model != "" {
		return routeModel(r), level
	}
	return t.meta().Model, t.meta().Thinking
}

// create turns a draft into a session on its first send: session.new (with
// staged settings), then subscribe and submit in that order (see created).
func (m *Model) create(t *tab, input *echo) tea.Cmd {
	if m.toast.tabID == t.id {
		m.toast = toast{}
	}
	if !t.explicit {
		t.order = m.newOrder()
	}
	// Keep a completed preview for an explicit retry if creation fails.
	// Pending replies cannot be applied while the tab is being bound.
	if t.commandsLoading {
		t.retireCommands()
	}
	t.creating, t.explicit = true, true
	input.firstSendAt = time.Now().Add(m.skew).UnixMilli()
	settings := input.settings
	t.nextBackend, t.nextRouteID, t.nextThinking = settings.backend, settings.route, settings.thinking
	return m.call(request{method: proto.MethodSessionNew, tab: t.id, cwd: t.cwd, draft: input.draft, action: actCreate}, proto.SessionNewParams{Cwd: t.cwd, ProjectCwd: t.projectCwd, Thinking: settings.thinking, RouteID: settings.route})
}

// Once failed, the original editor can return to New.
// Never replace a newer editor or silently change the rejected target.
func (m *Model) releaseCreation(t *tab) {
	t.explicit = t.draftProject() != m.opts.Cwd || m.newEditor() != nil
	t.nextBackend, t.nextRouteID, t.nextThinking = "", "", ""
}

// created binds the new handle and sends the waiting prompt.
func (m *Model) created(r request, t *tab, info proto.SessionInfo) tea.Cmd {
	if t == nil || t.session != "" {
		// The tab was closed meanwhile: nobody will use the session.
		return m.stopSession(info.Session, false)
	}
	t.retireCommands()
	t.session, t.logicalID, t.draftThinking = info.Session, info.LogicalID, ""
	if info.Source == "" {
		t.unpublishedID = info.LogicalID
	}
	m.absorbSummary(t)
	t.draftRoute, t.handoffBackend, t.projectCwd = "", "", ""
	t.cwd = cmp.Or(info.Cwd, t.cwd)
	input := t.setupInput()
	if input == nil || !t.sending {
		// Disconnected and reconnected meanwhile: just attach.
		return m.subscribe(t)
	}
	t.ready, t.subscribing = false, true
	return tea.Batch(m.refreshLater(), m.call(request{method: proto.MethodSessionSubscribe, session: t.session, logicalID: info.LogicalID, tab: t.id, action: actCreate, draft: r.draft, input: input}, windowSubscription(t.session)))
}
