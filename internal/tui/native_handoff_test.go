package tui

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func nativeRouteFixture() (*Model, *tab) {
	m := &Model{conn: &client.Client{}, routeThinking: map[string]string{}, previews: map[string]*proto.ModelsPreviewResult{}}
	x := m.addTab("/project")
	m.cur = x
	x.session, x.logicalID, x.ready = "source", "S", true
	x.snapshot = snapshot(x.session)
	v := &x.snapshot.Meta
	v.LogicalID, v.Source, v.ActiveRoute, v.ActiveThinking = x.logicalID, "pi", "B", ""
	v.Intents = []string{"steer", "next"}
	v.BindingEpoch, x.epoch = 3, 3
	v.Actions.Handoff = true
	piSecond := proto.ModelRoute{RouteID: "B2", BackendID: "pi", BackendName: "main", Provider: "p", Model: "second", Available: true, Thinking: []string{"low", "high"}}
	all := append(slices.Clone(routeRowsFixture()), piSecond)
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: all}
	x.footer.modelsFor, x.footer.models.Routes = x.session, all
	return m, x
}

func TestRoutePreparationDoesNotFlash(t *testing.T) {
	t.Parallel()
	m, x := nativeRouteFixture()
	x.snapshot.Meta.SwitchState = "preparing"
	require.That(t, len(m.extraLines(x, 80)) == 0)
	x.snapshot.Meta.SwitchState = "dispatching"
	require.That(t, len(m.extraLines(x, 80)) == 1)
}

func TestExistingSessionRestrictsModelPanelToOwner(t *testing.T) {
	t.Parallel()
	m, x := nativeRouteFixture()
	m.opts.StateDir = t.TempDir()
	m.opts.DaemonLocal = true
	rows := m.routeRows(x)
	require.That(t, len(rows) == 2 && !slices.ContainsFunc(rows, func(r proto.ModelRoute) bool { return r.BackendID != "pi" }), rows)
	require.That(t, len(m.backendFilters(x)) == 0, "existing session must not show cross-backend tabs")
	require.That(t, m.footerBackend(x) == "main (pi)", m.footerBackend(x))

	// Attempting to select a foreign backend route is rejected without touching local selection.
	m.chooseRoute(x, "A", "")
	require.That(t, len(m.lastRoute) == 0, "remembered a rejected pick")
	require.That(t, x.nextRouteID == "" && x.meta().ActiveRoute == "B" && m.toast.text != "", x.nextRouteID, m.toast.text)

	// Switching models within the same owning backend instance remains supported.
	m.toast = toast{}
	require.That(t, m.chooseRoute(x, "B2", "low") == nil && x.nextRouteID == "B2" && x.nextThinking == "low" && x.snapshot.Meta.ActiveRoute == "B")
	require.That(t, !m.canSteer(x))

	images := []view.Image{{Data: "AQID", MimeType: "image/png"}}
	p := m.submitStep(x, m.turnSettings(x, "next"), "next", "question", "question", images).p.(proto.SubmitParams)
	require.That(t, p.Thinking == "low" && p.RouteID == "B2" && p.Text == "question" && slices.Equal(p.Images, images), p)

	// Switching back to the active same-instance route restores explicit steering.
	require.That(t, m.chooseRoute(x, "B", "") == nil && m.canSteer(x))
	m.lastRoute = nil
	r, _ := m.nextRoute(&tab{cwd: x.cwd})
	require.That(t, r.RouteID == "B", "bound pick did not persist for new drafts")
}

func TestExplicitHandoffFlowFillsNewDraftWithOverwriteConfirm(t *testing.T) {
	t.Parallel()
	m, d, x := boundFixture(t)
	x.snapshot.Meta.Source = "pi"
	x.snapshot.Meta.ActiveRoute = "B"
	x.snapshot.Meta.Actions.Handoff = true
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{{OperationID: "queued-1", LogicalID: x.logicalID, State: "queued"}}
	x.snapshot.Meta.QueuePaused = true
	m.syncOwner(x)

	// Existing unsent text and image in New session trigger overwrite confirmation.
	fresh := m.composer()
	fresh.setDraft("keep new draft [image1]")
	fresh.images = []view.Image{{Data: "AQID", MimeType: "image/png"}}
	x.setDraft("keep source draft")
	m.cur = x

	allRoutes := routeRowsFixture()
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{Routes: allRoutes}, nil))
	handoffText := "# Conversation Handoff\n\n## Previous Conversation\n\n### User\n\nprior\n\n## Current Request\n\n"
	d.on(proto.MethodSessionHandoff, fixedReply(proto.SessionHandoffResult{
		TargetBackend: "cx",
		Cwd:           x.cwd,
		Text:          handoffText,
	}, nil))

	// Run /handoff while preview is uncached: fetches models.preview and opens destination picker.
	drain(t, m, m.openHandoffPicker())
	expect(t, d, proto.MethodModelsPreview, nil)
	picker := m.top()
	require.That(t, picker != nil && picker.tag == "handoff" && len(picker.options) == 1 && picker.options[0].value == "cx", picker)

	// Choosing the target backend calls session.handoff and prompts before overwriting New draft.
	m.pop(picker)
	drain(t, m, picker.choose(m, picker.options[0]))
	f := req(t, d)
	require.That(t, f.Method == proto.MethodSessionHandoff, f.Method)
	var params proto.SessionHandoffParams
	require.NoError(t, json.Unmarshal(f.Params, &params))
	require.That(t, params.Session == x.session && params.TargetBackend == "cx" && params.Target != nil, params)
	noQueuedRequest(t, d)

	confirm := m.top()
	require.That(t, confirm != nil && confirm.kind == kindConfirm && confirm.tag == "handoff-overwrite" && confirm.selected == 1, confirm)
	require.That(t, m.cur == x && fresh.editor.Value() == "keep new draft [image1]" && len(fresh.images) == 1, m.cur, fresh.editor.Value())

	// Canceling keeps the existing New draft and source session completely untouched.
	m.pop(confirm)
	drain(t, m, confirm.choose(m, option{value: "no"}))
	require.That(t, m.cur == x && fresh.editor.Value() == "keep new draft [image1]" && len(fresh.images) == 1 && !fresh.handoffDraft, fresh.editor.Value())

	// Confirming overwrite replaces New draft in place (still the single unlisted editor) and clears old images.
	drain(t, m, m.requestHandoff(x, "cx"))
	expect(t, d, proto.MethodSessionHandoff, nil)
	confirm = m.top()
	require.That(t, confirm != nil && confirm.tag == "handoff-overwrite", confirm)
	m.pop(confirm)
	drain(t, m, confirm.choose(m, option{value: "yes"}))
	noQueuedRequest(t, d)

	require.That(t, m.cur == fresh && !fresh.explicit && fresh.draftOnly(), m.cur, fresh)
	r, level := m.nextRoute(fresh)
	require.That(t, r.RouteID == "A" && level == "high" && fresh.draftRoute == "" && fresh.editor.Value() == handoffText && len(fresh.images) == 0, r, level, fresh.draftRoute, fresh.editor.Value(), len(fresh.images))
	require.That(t, fresh.handoffBackend == "cx" && fresh.handoffDraft, fresh.handoffBackend, fresh.handoffDraft)
	require.That(t, x.session == "h" && x.logicalID == "L" && x.editor.Value() == "keep source draft" && len(x.snapshot.Meta.PendingOperations) == 1, x.editor.Value())

	// Clearing the draft resets handoff metadata and hasDraft; whitespace, route, worktree, or orphaned images without markers never count as a draft.
	fresh.setDraft("")
	require.That(t, !fresh.handoffDraft && fresh.handoffBackend == "" && !fresh.hasDraft(), fresh.handoffDraft, fresh.handoffBackend, fresh.hasDraft())
	fresh.draftRoute, fresh.draftThinking, fresh.projectCwd = "A", "high", "/project"
	fresh.images = []view.Image{{Data: "AQID", MimeType: "image/png"}}
	fresh.setDraft("   \t\n ")
	require.That(t, !fresh.hasDraft(), "whitespace/route/worktree/orphaned-images alone must not count as a draft")
	fresh.draftRoute, fresh.draftThinking, fresh.projectCwd = "", "", ""
	fresh.setDraft("")
	m.activate(x)
	drain(t, m, m.requestHandoff(x, "cx"))
	expect(t, d, proto.MethodSessionHandoff, nil)
	require.That(t, m.top() == nil && m.cur == fresh && fresh.editor.Value() == handoffText && fresh.handoffBackend == "cx" && len(fresh.images) == 0, m.top(), m.cur)
}

func TestExplicitHandoffGuardsAndFailures(t *testing.T) {
	t.Parallel()
	m, d, x := boundFixture(t)
	x.snapshot.Meta.Source = "pi"
	x.snapshot.Meta.Actions.Handoff = false
	m.syncOwner(x)

	// /handoff is hidden from listing when Actions.Handoff is false.
	c, ok := findBuiltin("handoff")
	require.That(t, ok)
	_, listed := c.listing(x.actions())
	require.That(t, !listed, "handoff listed when unavailable")

	// Running /handoff on an ineligible session explains refusal without clearing editor or sending RPC.
	x.setDraft("/handoff")
	cmd, handled := m.slash("/handoff")
	require.That(t, handled && cmd == nil && x.editor.Value() == "/handoff" && m.toast.text != "", x.editor.Value(), m.toast.text)
	noQueuedRequest(t, d)

	// Revoking Actions.Handoff while picker is open closes the modal and rejects stale selection.
	x.snapshot.Meta.Actions.Handoff = true
	m.syncOwner(x)
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	drain(t, m, m.openHandoffPicker())
	picker := m.top()
	require.That(t, picker != nil && picker.tag == "handoff")
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Handoff = false })
	require.That(t, m.top() == nil, "revoked handoff grant left picker open")
	drain(t, m, picker.choose(m, picker.options[0]))
	noQueuedRequest(t, d)

	// A refused session.handoff leaves source untouched and explains the reason.
	patchMeta(t, m, x.session, func(s *proto.SessionMeta) { s.Actions.Handoff = true })
	x.setDraft("source draft")
	d.on(proto.MethodSessionHandoff, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: proto.HandoffBusy, Message: "session busy"}
	})
	drain(t, m, m.requestHandoff(x, "cx"))
	expect(t, d, proto.MethodSessionHandoff, nil)
	require.That(t, m.cur == x && !x.handoffing && x.editor.Value() == "source draft" && strings.Contains(m.toast.text, "当前轮次"), m.toast.text)

	// Draft tabs refuse /handoff directly without any RPC.
	draft := m.addTab(x.cwd)
	m.cur = draft
	drain(t, m, m.openHandoffPicker())
	require.That(t, strings.Contains(m.toast.text, "/model"), m.toast.text)
	noQueuedRequest(t, d)
	_ = tea.KeyEnter
}

func TestHandoffTargetPreservedWithoutSilentFallback(t *testing.T) {
	t.Parallel()
	handoffText := "# Conversation Handoff\n\n## Previous Conversation\n\n### User\n\nprior\n\n## Current Request\n\n"

	t.Run("rejects_mismatched_target_backend", func(t *testing.T) {
		m, d, x := boundFixture(t)
		x.snapshot.Meta.Source = "pi"
		x.snapshot.Meta.Actions.Handoff = true
		m.syncOwner(x)
		m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
		beforeTabs := len(m.tabs)
		d.on(proto.MethodSessionHandoff, fixedReply(proto.SessionHandoffResult{
			TargetBackend: "other",
			Cwd:           x.cwd,
			Text:          handoffText,
		}, nil))

		drain(t, m, m.requestHandoff(x, "cx"))
		expect(t, d, proto.MethodSessionHandoff, nil)
		require.That(t, len(m.tabs) == beforeTabs && m.cur == x && !x.handoffing && m.toast.text != "", len(m.tabs), m.toast.text)
	})

	t.Run("never_falls_back_to_another_backend_when_target_unavailable", func(t *testing.T) {
		m, d, x := boundFixture(t)
		x.snapshot.Meta.Source = "pi"
		x.snapshot.Meta.Actions.Handoff = true
		m.syncOwner(x)
		piOnly := []proto.ModelRoute{routeRowsFixture()[1]} // route B on pi
		// The remembered model is on pi, not the handoff target.
		m.lastRoute = map[string]string{m.daemonKey(): "B"}
		m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: piOnly}
		d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{Routes: piOnly}, nil))
		d.on(proto.MethodSessionHandoff, fixedReply(proto.SessionHandoffResult{
			TargetBackend: "cx",
			Cwd:           x.cwd,
			Text:          handoffText,
		}, nil))

		drain(t, m, m.requestHandoff(x, "cx"))
		expect(t, d, proto.MethodSessionHandoff, nil)
		_ = queued(d)

		nt := m.cur
		require.That(t, nt != x && nt.draftOnly() && nt.handoffBackend == "cx" && nt.draftRoute == "" && nt.editor.Value() == handoffText, nt)
		r, _ := m.nextRoute(nt)
		require.That(t, r.RouteID == "" && r.BackendID == "", "handoff draft silently fell back to another backend", r)
		require.That(t, m.footerBackend(nt) == "cx", m.footerBackend(nt))

		// Sending while target backend is unavailable must be blocked without silent fallback.
		nt.setDraft(handoffText + "follow up")
		drain(t, m, m.send(false))
		noQueuedRequest(t, d)
		require.That(t, nt.editor.Value() == handoffText+"follow up" && strings.Contains(m.toast.text, "/model"), nt.editor.Value(), m.toast.text)

		// When cx returns, the handoff targets cx without replacing the pi preference.
		m.previews[nt.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
		r, level := m.nextRoute(nt)
		require.That(t, r.RouteID == "A" && r.BackendID == "cx" && level == "high", r, level)
		require.That(t, m.lastRoute[m.daemonKey()] == "B" && nt.draftRoute == "", "handoff staged or saved a model")

		// If cx disappears again after choosing A, send must still be blocked (no fallback to pi).
		m.chooseRoute(nt, "A", "high")
		m.previews[nt.cwd] = &proto.ModelsPreviewResult{Routes: piOnly}
		r, _ = m.nextRoute(nt)
		require.That(t, r.RouteID == "", r)
		drain(t, m, m.send(false))
		noQueuedRequest(t, d)

		// Restoring cx lets the handoff draft send explicitly to cx with Handoff=true.
		m.previews[nt.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}

		createdSnap := snapshot("new-cx")
		createdSnap.Meta.LogicalID = "L-cx"
		createdSnap.Meta.Source = "cx"

		createdSnap.Meta.ActiveRoute, createdSnap.Meta.ActiveThinking = "", ""
		createdSnap.Meta.Busy = false
		createdSnap.Meta.Intents = []string{"next"}
		d.on(proto.MethodSessionNew, fixedReply(proto.SessionOpened{Session: proto.SessionInfo{Session: "new-cx", LogicalID: "L-cx", Source: "cx"}}, nil))
		d.on(proto.MethodSessionSubscribe, fixedReply(createdSnap, nil))
		d.on(proto.MethodSessionSubmit, func(f proto.Frame) (any, *proto.Error) {
			p, _ := decode[proto.SubmitParams](f.Params)
			lid := "L-cx"
			if p.Session == "new-pi" {
				lid = "L-pi"
			}
			return proto.OperationStatus{LogicalID: lid, OperationID: p.OperationID, RouteID: p.RouteID, State: "accepted"}, nil
		})
		drain(t, m, m.send(false))
		f := req(t, d)
		require.That(t, f.Method == proto.MethodSessionNew, f.Method)
		var createParams proto.SessionNewParams
		require.NoError(t, json.Unmarshal(f.Params, &createParams))
		require.That(t, createParams.RouteID == "A", createParams)
		var firstSubmit proto.SubmitParams
		expect(t, d, proto.MethodSessionSubmit, &firstSubmit)
		require.That(t, firstSubmit.Handoff && firstSubmit.RouteID == "A", firstSubmit)
		require.That(t, nt.handoffBackend == "" && !nt.handoffDraft, "handoff flag should clear after first accepted submit", nt.handoffBackend, nt.handoffDraft)

		// Second ordinary turn on the created session must not set Handoff.
		nt.setDraft("ordinary follow-up")
		drain(t, m, m.send(false))
		var secondSubmit proto.SubmitParams
		expect(t, d, proto.MethodSessionSubmit, &secondSubmit)
		require.That(t, !secondSubmit.Handoff && secondSubmit.Text == "ordinary follow-up", secondSubmit)

		// Ordinary draft starting with the same Markdown heading is NOT treated as a handoff draft.
		ordinary := m.addTab(x.cwd)
		m.cur = ordinary
		ordinary.setDraft(handoffText + "ordinary user note")
		ordRoute, _ := m.nextRoute(ordinary)
		require.That(t, ordRoute.RouteID == "B" && ordRoute.BackendID == "pi", ordRoute)
		ordSnap := snapshot("new-pi")
		ordSnap.Meta.LogicalID = "L-pi"
		ordSnap.Meta.Source = "pi"

		ordSnap.Meta.ActiveRoute, ordSnap.Meta.ActiveThinking = "", ""
		ordSnap.Meta.Busy = false
		ordSnap.Meta.Intents = []string{"next"}
		d.on(proto.MethodSessionNew, fixedReply(proto.SessionOpened{Session: proto.SessionInfo{Session: "new-pi", LogicalID: "L-pi", Source: "pi"}}, nil))
		d.on(proto.MethodSessionSubscribe, fixedReply(ordSnap, nil))
		drain(t, m, m.send(false))
		var ordSubmit proto.SubmitParams
		expect(t, d, proto.MethodSessionSubmit, &ordSubmit)
		require.That(t, !ordSubmit.Handoff && ordSubmit.RouteID == "B", ordSubmit)
	})
}

func TestHandoffLateResponseDoesNotStealFocus(t *testing.T) {
	t.Parallel()
	handoffText := "# Conversation Handoff\n\n## Previous Conversation\n\n### User\n\nprior\n\n## Current Request\n\n"
	m, d, x := boundFixture(t)
	x.snapshot.Meta.Source = "pi"
	x.snapshot.Meta.Actions.Handoff = true
	m.syncOwner(x)
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}

	other := m.addTab(x.cwd)
	other.explicit = true
	other.setDraft("working in another tab")
	m.cur = x
	x.setDraft("/handoff")

	// Start handoff while on x, then switch focus to other before daemon replies.
	d.on(proto.MethodSessionHandoff, fixedReply(proto.SessionHandoffResult{
		TargetBackend: "cx",
		Cwd:           x.cwd,
		Text:          handoffText,
	}, nil))
	cmd := m.requestHandoff(x, "cx")
	require.That(t, cmd != nil)
	require.That(t, cmd() == nil)
	m.activate(other)
	require.That(t, m.cur == other)

	// Deliver the queued request and its reply after the user already switched tabs.
	expect(t, d, proto.MethodSessionHandoff, nil)
	drain(t, m, m.receive(<-m.conn.Events()))

	// User must remain on other tab; New session draft is filled in background without becoming explicit.
	require.That(t, m.cur == other && other.editor.Value() == "working in another tab", m.cur, other.editor.Value())
	nt := m.newEditor()
	require.That(t, nt != nil && !nt.explicit && nt.draftOnly() && nt.editor.Value() == handoffText && nt.handoffBackend == "cx" && nt.handoffDraft, nt)
	require.That(t, x.editor.Value() == "", "bare /handoff on source tab should clear once draft is prepared", x.editor.Value())

	// Late reply while user is elsewhere and New draft already has unsent text must NOT overwrite or pop up a modal.
	nt.setDraft("keep user draft")
	m.activate(x)
	cmd = m.requestHandoff(x, "cx")
	require.That(t, cmd != nil && cmd() == nil)
	m.activate(other)
	expect(t, d, proto.MethodSessionHandoff, nil)
	drain(t, m, m.receive(<-m.conn.Events()))
	require.That(t, m.cur == other && m.top() == nil && nt.editor.Value() == "keep user draft" && m.toast.text != "", m.cur, m.top(), nt.editor.Value(), m.toast.text)

	// Also verify switching to Home before the reply arrives does not steal focus from Home when New draft is empty.
	nt.setDraft("")
	m.activate(x)
	cmd = m.requestHandoff(x, "cx")
	require.That(t, cmd != nil && cmd() == nil)
	m.goHome()
	home := m.cur
	require.That(t, home != x && home.home)
	expect(t, d, proto.MethodSessionHandoff, nil)
	drain(t, m, m.receive(<-m.conn.Events()))
	require.That(t, m.cur == home && home.home && home.editor.Value() == handoffText, "late handoff reply stole focus from Home", m.cur)
}

func TestHandoffSlashRejectsArgsAndPreservesEditor(t *testing.T) {
	t.Parallel()
	handoffText := "# Conversation Handoff\n\n## Previous Conversation\n\n### User\n\nprior\n\n## Current Request\n\n"
	m, d, x := boundFixture(t)
	x.snapshot.Meta.Source = "pi"
	x.snapshot.Meta.Actions.Handoff = true
	m.syncOwner(x)
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}

	// 1. Single-line arg and multiline user body after /handoff must be refused with full editor preserved.
	for _, body := range []string{"/handoff cx", "/handoff\nline 2\nline 3", "/handoff \t extra\nmore"} {
		m.toast = toast{}
		x.setDraft(body)
		before := x.editor.Value()
		cmd, handled := m.slash(before)
		require.That(t, handled && cmd == nil && m.top() == nil && x.editor.Value() == before && m.toast.text != "", body, x.editor.Value(), m.toast.text)
		noQueuedRequest(t, d)
	}

	// 2. Canceling the picker preserves original editor content.
	x.setDraft("/handoff")
	cmd, handled := m.slash("/handoff")
	require.That(t, handled && cmd == nil && m.top() != nil && m.top().tag == "handoff")
	m.pop(m.top())
	require.That(t, x.editor.Value() == "/handoff", "canceling handoff picker cleared editor", x.editor.Value())
	noQueuedRequest(t, d)

	// 3. Failed models.preview preserves original editor content.
	delete(m.previews, x.cwd)
	d.on(proto.MethodModelsPreview, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Message: "preview down"}
	})
	x.setDraft("/handoff")
	cmd, handled = m.slash("/handoff")
	require.That(t, handled)
	drain(t, m, cmd)
	expect(t, d, proto.MethodModelsPreview, nil)
	require.That(t, m.top() == nil && x.editor.Value() == "/handoff", x.editor.Value())

	// 4. Failed session.handoff preserves original editor content.
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	d.on(proto.MethodSessionHandoff, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: proto.HandoffBusy, Message: "busy"}
	})
	x.setDraft("/handoff")
	cmd, handled = m.slash("/handoff")
	require.That(t, handled && cmd == nil && m.top() != nil && m.top().tag == "handoff")
	picker := m.top()
	m.pop(picker)
	drain(t, m, picker.choose(m, picker.options[0]))
	expect(t, d, proto.MethodSessionHandoff, nil)
	require.That(t, x.editor.Value() == "/handoff" && !x.handoffing, x.editor.Value())

	// 5. Successful session.handoff clears bare /handoff on source and opens draft.
	d.on(proto.MethodSessionHandoff, fixedReply(proto.SessionHandoffResult{
		TargetBackend: "cx",
		Cwd:           x.cwd,
		Text:          handoffText,
	}, nil))
	cmd, handled = m.slash("/handoff")
	require.That(t, handled && m.top() != nil)
	picker = m.top()
	m.pop(picker)
	drain(t, m, picker.choose(m, picker.options[0]))
	expect(t, d, proto.MethodSessionHandoff, nil)
	require.That(t, x.editor.Value() == "" && m.cur != x && m.cur.editor.Value() == handoffText, x.editor.Value(), m.cur.editor.Value())
}

func TestHandoffMetadataPreservedAcrossRecovery(t *testing.T) {
	t.Parallel()
	handoffText := "# Conversation Handoff\n\n## Previous Conversation\n\n### User\n\nprior\n\n## Current Request\n\ncontinue"
	m, d, x := boundFixture(t)
	x.snapshot.Meta.Source = "pi"
	x.snapshot.Meta.Actions.Handoff = true
	m.syncOwner(x)
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}

	d.on(proto.MethodSessionHandoff, fixedReply(proto.SessionHandoffResult{
		TargetBackend: "cx",
		Cwd:           x.cwd,
		Text:          handoffText,
	}, nil))
	drain(t, m, m.requestHandoff(x, "cx"))
	expect(t, d, proto.MethodSessionHandoff, nil)
	_ = queued(d)
	nt := m.cur
	require.That(t, nt != x && nt == m.newEditor() && !nt.explicit && nt.handoffBackend == "cx" && nt.handoffDraft, nt)

	// 1. session.new pre-write refusal runs releaseCreation; handoff returns to New draft keeping handoffBackend/handoffDraft.
	d.on(proto.MethodSessionNew, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "reconciliation_required", Message: "blocked"}))
	drain(t, m, m.send(false))
	expect(t, d, proto.MethodSessionNew, nil)
	require.That(t, !nt.explicit && nt.handoffBackend == "cx" && nt.handoffDraft && nt.editor.Value() == handoffText, nt.explicit, nt.handoffBackend, nt.handoffDraft, nt.editor.Value())

	// A private draft has no published source yet. Only its creator can use
	// the backend fixed by session.new, including after a pre-write refusal.
	createdSnap := snapshot("new-cx")
	createdSnap.Meta.LogicalID = "L-cx"
	createdSnap.Meta.Source, createdSnap.Meta.Availability = "", ""
	createdSnap.Meta.ActiveRoute, createdSnap.Meta.ActiveThinking = "", ""
	createdSnap.Meta.Busy = false
	createdSnap.Meta.Intents = []string{"next"}
	d.on(proto.MethodSessionNew, fixedReply(proto.SessionOpened{Session: createdSnap.Meta.SessionInfo}, nil))
	d.on(proto.MethodSessionSubscribe, fixedReply(createdSnap, nil))
	d.on(proto.MethodSessionSubmit, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "binding_changed", Message: "changed"}))
	drain(t, m, m.send(false))
	expect(t, d, proto.MethodSessionNew, nil)
	var refusedSubmit proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &refusedSubmit)
	require.That(t, refusedSubmit.Handoff && refusedSubmit.RouteID == "A" && refusedSubmit.Text == handoffText && nt.session == "new-cx" && nt.handoffBackend == "" && nt.handoffDraft && nt.editor.Value() == handoffText,
		refusedSubmit, nt.handoffBackend, nt.handoffDraft, nt.editor.Value())
	require.That(t, nt.routeOwner() == "cx" && nt.meta().Source == "", "reservation must not alter daemon metadata")

	// 3. Retry returns unknown -> held in t.uncertain with handoff=true; composer no longer carries handoffDraft
	// so an ordinary send does not falsely set Handoff, while recoverInput restores handoffDraft=true.
	d.on(proto.MethodSessionSubmit, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SubmitParams](f.Params)
		return proto.OperationStatus{LogicalID: "L-cx", OperationID: p.OperationID, RouteID: p.RouteID, State: "unknown", Seq: 1}, nil
	})
	drain(t, m, m.send(false))
	var unknownSubmit proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &unknownSubmit)
	require.That(t, unknownSubmit.Handoff && unknownSubmit.RouteID == refusedSubmit.RouteID && unknownSubmit.OperationID != refusedSubmit.OperationID && !nt.handoffDraft && nt.editor.Value() == "", unknownSubmit.Handoff, nt.handoffDraft, nt.editor.Value())
	held, ok := nt.uncertain[unknownSubmit.OperationID]
	require.That(t, ok && held.handoff && held.draft == handoffText, ok, held)

	// Unrelated ordinary input while handoff is held must NOT inherit Handoff=true.
	d.on(proto.MethodSessionSubmit, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SubmitParams](f.Params)
		return proto.OperationStatus{LogicalID: "L-cx", OperationID: p.OperationID, RouteID: p.RouteID, State: "accepted", Seq: 2}, nil
	})
	nt.setDraft("unrelated follow-up")
	drain(t, m, m.send(false))
	var ordinarySubmit proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &ordinarySubmit)
	require.That(t, !ordinarySubmit.Handoff && ordinarySubmit.Text == "unrelated follow-up", ordinarySubmit)

	// Explicit recoverInput restores both the body and handoffDraft=true.
	m.recoverInput(nt, unknownSubmit.OperationID)
	require.That(t, nt.handoffDraft && nt.editor.Value() == handoffText, nt.handoffDraft, nt.editor.Value())

	// 4. Queued handoff operation later cancelled via operationUpdate(unsent) restores body + handoffDraft=true.
	d.on(proto.MethodSessionSubmit, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SubmitParams](f.Params)
		return proto.OperationStatus{LogicalID: "L-cx", OperationID: p.OperationID, RouteID: p.RouteID, State: "queued", Seq: 3}, nil
	})
	drain(t, m, m.send(false))
	var queuedSubmit proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &queuedSubmit)
	require.That(t, queuedSubmit.Handoff && !nt.handoffDraft && nt.unsent[queuedSubmit.OperationID].handoff, queuedSubmit.Handoff, nt.handoffDraft, nt.unsent[queuedSubmit.OperationID])

	m.operationUpdate(nt, proto.OperationStatus{LogicalID: "L-cx", OperationID: queuedSubmit.OperationID, RouteID: "A", State: "cancelled", Seq: 4})
	require.That(t, nt.handoffDraft && nt.editor.Value() == handoffText, nt.handoffDraft, nt.editor.Value())

	// Final explicit resend preserves Handoff=true and clears it on acceptance.
	d.on(proto.MethodSessionSubmit, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SubmitParams](f.Params)
		return proto.OperationStatus{LogicalID: "L-cx", OperationID: p.OperationID, RouteID: p.RouteID, State: "accepted", Seq: 5}, nil
	})
	drain(t, m, m.send(false))
	var finalSubmit proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &finalSubmit)
	require.That(t, finalSubmit.Handoff && !nt.handoffDraft, finalSubmit.Handoff, nt.handoffDraft)
}
