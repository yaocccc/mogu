package tui

import (
	"cmp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// Drafts and cold sessions have no running Pi. Like pi-goui's draft tabs,
// their footer and pickers use metadata only (models.preview) and settings
// chosen there are staged locally; the first send creates the session
// (session.new carries them) or applies them before the prompt. Nothing here
// starts Pi before the user actually sends.

const (
	actApplyStaged = "staged"
	actCreate      = "create"
)

// requestPreview refreshes models.preview for new sessions in cwd.
func (m *Model) requestPreview(cwd string) tea.Cmd {
	if cwd == "" {
		return nil
	}
	return m.call(request{method: proto.MethodModelsPreview, cwd: cwd}, proto.ModelsPreviewParams{Cwd: cwd})
}

// previewFor returns the cached preview for an offline tab.
func (m *Model) previewFor(t *tab) *proto.ModelsPreviewResult {
	if (t.session != "" || t.file != "") && !m.routes {
		return t.preview
	}
	return m.previews[t.cwd]
}

// fetchPreview asks for the tab's preview and runs action when it arrives.
func (m *Model) fetchPreview(t *tab, action string, step int) tea.Cmd {
	r := request{method: proto.MethodModelsPreview, tab: t.id, action: action, step: step}
	p := proto.ModelsPreviewParams{Cwd: t.cwd}
	if t.file != "" && !m.routes {
		r.file, p = t.file, proto.ModelsPreviewParams{File: t.file}
	} else {
		r.cwd = t.cwd
	}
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
		if m.routes && t.footer.pinned {
			opts, _, _ := m.routeOptions(t)
			if i := t.footer.cursor; i >= 0 && i < len(opts) && !opts[i].selected {
				cursorRoute = opts[i].route
			}
		}
	}
	if r.file != "" {
		if t == nil || !sameFile(t.file, r.file) {
			return nil
		}
		t.preview = &v
	} else {
		m.previews[r.cwd] = &v
	}
	if t == nil || r.action == "" || t != m.cur {
		return nil
	}
	if r.action == actFooter {
		if t.footer.pinned {
			m.focusFooterRoute(t, cursorRoute)
		}
		return nil
	}
	return m.cyclePreview(t, r.action, r.step)
}

// shownSettings is what the footer displays: staged values first, then the
// session's own, then the preview's defaults.
func (m *Model) shownSettings(t *tab) (view.ModelInfo, string) {
	if m.routes {
		if r, level := m.selectedRoute(t); r.RouteID != "" {
			return routeModel(r), level
		}
	}
	meta := t.meta()
	model, thinking := meta.Model, meta.Thinking
	if m.routes && (t.session != "" || t.logicalID != "") {
		return model, thinking // a project's draft preview may belong to another backend
	}
	if pv := m.previewFor(t); pv != nil {
		if model.ID == "" {
			model = pv.Current
		}
		thinking = cmp.Or(thinking, pv.Thinking)
	}
	if t.staged.model.ID != "" {
		if modelKey(t.staged.model) != modelKey(model) {
			thinking = "" // the effective level belongs to the previous model
		}
		model = t.staged.model
	}
	return model, cmp.Or(t.staged.thinking, thinking)
}

// Like pi-goui's cycleDraftModel, step through enabled models only.
func (m *Model) cyclePreview(t *tab, method string, step int) tea.Cmd {
	pv := m.previewFor(t)
	if pv == nil {
		return m.fetchPreview(t, method, step)
	}
	current, level := m.shownSettings(t)
	if method == proto.MethodSessionThinkingLevels {
		levels := m.thinkingLevels(t)
		if len(levels) == 0 {
			return m.warn(m.tr("Thinking levels are available once the session starts (after the first message)", "思考档位在会话启动后可选（发送第一条消息后）"))
		}
		return m.stageThinking(t, nextThinking(levels, level))
	}
	models := previewModels(pv, false)
	if len(models) == 0 {
		if current.ID == "" {
			return m.warn(m.tr("The model list is available once the session starts (after the first message)", "模型列表在会话启动后可用（发送第一条消息后）"))
		}
		models = []view.ModelInfo{current}
	}
	next := cycleModel(models, current, step)
	if t.draftRoute != "" || modelKey(next) != modelKey(current) {
		t.draftRoute = "" // explicit legacy reselection replaces the route
		t.staged = staged{model: next}
	}
	m.notice(m.tr("Selected ", "已选择 ") + next.ID + m.tr(" · applies on first send", " · 首次发送时生效"))
	return nil
}

// levelOrder is pi-goui's footer order for thinking levels.
var levelOrder = []string{"off", "minimal", "low", "medium", "high", "xhigh"}

func sortLevels(levels []string) []string {
	rank := func(l string) int {
		if i := slices.Index(levelOrder, l); i >= 0 {
			return i
		}
		return len(levelOrder)
	}
	slices.SortStableFunc(levels, func(a, b string) int {
		return cmp.Or(rank(a)-rank(b), strings.Compare(a, b))
	})
	return slices.Compact(levels)
}

func (m *Model) stageThinking(t *tab, action string) tea.Cmd {
	t.staged.thinking = action
	return m.notice(m.tr("Thinking level ", "思考档位 ") + action + m.tr(" · applies on first send", " · 首次发送时生效"))
}

// stagedSteps applies offline choices to a session before its prompt.
func (m *Model) stagedSteps(t *tab) []step {
	var out []step
	if x := t.staged.model; x.ID != "" {
		out = append(out, step{request{method: proto.MethodSessionSetModel, session: t.session, tab: t.id, action: actApplyStaged}, proto.SetModelParams{Session: t.session, Provider: x.Provider, ID: x.ID}})
	}
	if l := t.staged.thinking; l != "" {
		out = append(out, step{request{method: proto.MethodSessionSetThinking, session: t.session, tab: t.id, action: actApplyStaged}, proto.SetThinkingParams{Session: t.session, Level: l}})
	}
	return out
}

// create turns a draft into a session on its first send: session.new (with
// staged settings), then subscribe and prompt in that order (see created).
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
	if m.routes {
		r, level := m.selectedRoute(t)
		t.creationID, t.creationState = operationID(), "" // a previous receipt says nothing about this ID
		return m.call(request{method: proto.MethodSessionNew, tab: t.id, op: t.creationID, model: r.RouteID, cwd: t.cwd, draft: draft, action: actCreate}, proto.SessionNewParams{Cwd: t.cwd, Thinking: level, RouteID: r.RouteID, CreationID: t.creationID})
	}
	p := proto.SessionNewParams{Cwd: t.cwd, Provider: t.staged.model.Provider, ModelID: t.staged.model.ID, Thinking: t.staged.thinking}
	return m.call(request{method: proto.MethodSessionNew, tab: t.id, draft: draft, cwd: t.cwd, action: actCreate}, p)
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
	t.session, t.logicalID, t.creationID, t.creationState, t.staged = info.Session, info.LogicalID, "", "", staged{}
	m.saveTab(t, info.Modified)
	t.draftRoute = ""
	t.cwd = cmp.Or(info.Cwd, t.cwd)
	if t.echo == nil || !t.sending {
		// Disconnected and reconnected meanwhile: just attach.
		return m.subscribe(t)
	}
	text := t.echo.text
	t.ready, t.subscribing = false, true
	if m.routes {
		if info.SelectedRoute == "" || info.SelectedRoute != r.model {
			t.restoreDraft(r.draft, t.echo.images)
			t.echo = nil
			t.sending = false
			t.subscribing = false
			return m.subscribe(t)
		}
		return tea.Batch(m.refreshLater(), m.call(request{method: proto.MethodSessionSubscribe, session: t.session, logicalID: info.LogicalID, tab: t.id, model: info.SelectedRoute, version: info.SelectionVersion, action: actCreate, draft: r.draft, input: &proto.PromptParams{Text: text, Images: t.echo.images}}, windowSubscription(t.session)))
	}
	return tea.Batch(m.refreshLater(), m.seq(
		step{request{method: proto.MethodSessionSubscribe, session: t.session, tab: t.id, action: actCreate, draft: r.draft}, windowSubscription(t.session)},
		step{request{method: proto.MethodSessionPrompt, session: t.session, tab: t.id, draft: r.draft}, proto.PromptParams{Session: t.session, Text: text, Images: t.echo.images}},
	))
}
