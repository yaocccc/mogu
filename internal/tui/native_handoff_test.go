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
	v.LogicalID, v.Source, v.SelectedRoute, v.ActiveRoute = x.logicalID, "pi", "B", "B"
	v.SelectedThinking = "" // Route B has no thinking levels.
	v.Intents = []string{"steer", "followUp", "next"}
	v.BindingEpoch, x.epoch = 3, 3
	v.Actions.Handoff = true
	piSecond := proto.ModelRoute{RouteID: "B2", BackendID: "pi", BackendName: "main", Provider: "p", Model: "second", Available: true, Thinking: []string{"low", "high"}}
	all := append(slices.Clone(routeRowsFixture()), piSecond)
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: all, DefaultRoute: "A"}
	x.footer.modelsFor, x.footer.models.Routes = x.session, all
	return m, x
}

func TestRoutePreparationDoesNotFlash(t *testing.T) {
	m, x := nativeRouteFixture()
	x.snapshot.Meta.SwitchState = "preparing"
	require.That(t, len(m.extraLines(x, 80)) == 0)
	x.snapshot.Meta.SwitchState = "dispatching"
	require.That(t, len(m.extraLines(x, 80)) == 1)
}

func TestExistingSessionRestrictsModelPanelToOwner(t *testing.T) {
	m, x := nativeRouteFixture()
	rows := m.routeRows(x)
	require.That(t, len(rows) == 2 && !slices.ContainsFunc(rows, func(r proto.ModelRoute) bool { return r.BackendID != "pi" }), rows)
	require.That(t, len(m.backendFilters(x)) == 0, "existing session must not show cross-backend tabs")
	require.That(t, m.footerBackend(x) == "main (pi)", m.footerBackend(x))

	// Attempting to select a foreign backend route is rejected without touching local selection.
	m.chooseRoute(x, "A", "")
	require.That(t, x.localRoute == "" && x.meta().SelectedRoute == "B" && m.toast.text != "", x.localRoute, m.toast.text)

	// Switching models within the same owning backend instance remains supported.
	m.toast = toast{}
	require.That(t, m.chooseRoute(x, "B2", "low") == nil && x.meta().SelectedRoute == "B2" && x.meta().SelectedThinking == "low" && x.snapshot.Meta.SelectedRoute == "B")
	require.That(t, routedIntent(x, false) == "next" && routedIntent(x, true) == "next")

	images := []view.Image{{Data: "AQID", MimeType: "image/png"}}
	p := m.submitStep(x, x.meta().SelectedRoute, 7, "next", "question", "question", images).p.(proto.SubmitParams)
	require.That(t, p.LocalRoute && p.Thinking == "low" && p.RouteID == "B2" && *p.ExpectedSelectionVersion == 7 && p.Text == "question" && slices.Equal(p.Images, images), p)

	// Switching back to the active same-instance route restores steer/followUp.
	require.That(t, m.chooseRoute(x, "B", "") == nil && routedIntent(x, false) == "steer" && routedIntent(x, true) == "followUp")
}

func TestExplicitHandoffFlowOpensIndependentDraft(t *testing.T) {
	m, d, x := boundFixture(t)
	x.snapshot.Meta.Source = "pi"
	x.snapshot.Meta.SelectedRoute = "B"
	x.snapshot.Meta.ActiveRoute = "B"
	x.snapshot.Meta.Actions.Handoff = true
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{{OperationID: "queued-1", LogicalID: x.logicalID, State: "queued"}}
	x.snapshot.Meta.QueuePaused = true
	m.syncOwner(x)

	// Keep an unrelated New draft tab and source draft text to verify neither is touched.
	fresh := m.addTab(x.cwd)
	fresh.setDraft("keep new draft")
	x.setDraft("keep source draft")
	m.cur = x

	allRoutes := routeRowsFixture()
	d.on(proto.MethodModelsPreview, fixedReply(proto.ModelsPreviewResult{Routes: allRoutes, DefaultRoute: "A"}, nil))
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

	// Choosing the target backend calls session.handoff and opens a new independent draft tab.
	drain(t, m, picker.choose(m, picker.options[0]))
	f := req(t, d)
	require.That(t, f.Method == proto.MethodSessionHandoff, f.Method)
	var params proto.SessionHandoffParams
	require.NoError(t, json.Unmarshal(f.Params, &params))
	require.That(t, params.Session == x.session && params.TargetBackend == "cx" && params.Target != nil, params)
	noQueuedRequest(t, d)

	// Verify new independent draft tab is active with pre-filled sanitized draft and target route.
	nt := m.cur
	require.That(t, nt != x && nt != fresh && nt.explicit && nt.draftOnly(), nt)
	require.That(t, nt.draftRoute == "A" && nt.draftThinking == "high" && nt.editor.Value() == handoffText, nt.draftRoute, nt.draftThinking, nt.editor.Value())

	// Source session and unrelated New draft must remain completely unchanged.
	require.That(t, x.session == "h" && x.logicalID == "L" && x.editor.Value() == "keep source draft" && len(x.snapshot.Meta.PendingOperations) == 1, x.editor.Value())
	require.That(t, fresh.editor.Value() == "keep new draft" && !fresh.explicit, fresh.editor.Value())
}

func TestExplicitHandoffGuardsAndFailures(t *testing.T) {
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
	cmd, handled := m.slash("/handoff", false)
	require.That(t, handled && cmd == nil && x.editor.Value() == "/handoff" && m.toast.text != "", x.editor.Value(), m.toast.text)
	noQueuedRequest(t, d)

	// Revoking Actions.Handoff while picker is open closes the modal and rejects stale selection.
	x.snapshot.Meta.Actions.Handoff = true
	m.syncOwner(x)
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture(), DefaultRoute: "A"}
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
