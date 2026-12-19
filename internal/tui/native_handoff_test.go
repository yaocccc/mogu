package tui

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func nativeRouteFixture() (*Model, *tab) {
	m := &Model{conn: &client.Client{}, routeThinking: map[string]string{}}
	x := m.addTab("/project")
	m.cur = x
	x.session, x.logicalID, x.ready = "source", "S", true
	x.snapshot = snapshot(x.session)
	v := &x.snapshot.Meta
	v.LogicalID, v.Source, v.SelectedRoute, v.ActiveRoute = x.logicalID, "pi", "B", "B"
	v.SelectedThinking = "" // Route B has no thinking levels.
	v.Intents = []string{"steer", "followUp", "next"}
	v.BindingEpoch, x.epoch = 3, 3
	x.footer.modelsFor, x.footer.models.Routes = x.session, routeRowsFixture()
	return m, x
}

func TestRoutePreparationDoesNotFlash(t *testing.T) {
	m, x := nativeRouteFixture()
	x.snapshot.Meta.SwitchState = "preparing"
	require.That(t, len(m.extraLines(x, 80)) == 0)
	x.snapshot.Meta.SwitchState = "transferring"
	require.That(t, len(m.extraLines(x, 80)) == 1)
}

func TestNativeHandoffHintAboveWorkingLine(t *testing.T) {
	m, x := nativeRouteFixture()
	m.opts.Keys = config.DefaultBindings()
	m.opts.Theme.Language = i18n.Chinese
	m.width, m.height = 80, 24
	x.comp = completion{kind: '/', items: []compItem{{label: "/model"}}}
	m.chooseRoute(x, "A", "")
	require.That(t, m.toast.text == "", "model selection opened a toast", m.toast.text)
	require.That(t, strings.Contains(m.handoffHint(x), "重连后不跟随"), m.handoffHint(x))
	for _, w := range []int{80, 26} {
		rows, cursor := m.mainView(w, m.height)
		top := m.lay.editorTop
		hint, working := ansi.Strip(rows[top-2]), ansi.Strip(rows[top-1])
		require.Thatf(t, strings.HasPrefix(hint, " 下次发送 → cx") && strings.HasPrefix(working, " 运行中") && ansi.StringWidth(hint) == w && len(rows) == m.height && cursor != nil && cursor.Y == top+1, "misaligned hint %q, working %q, cursor %+v, editor top %d", hint, working, cursor, top)
		require.That(t, m.lay.compY+m.lay.compRows == top-2 && strings.Contains(rows[top-3], "/model"), "completion covered the handoff hint")
	}
	rows, cursor := m.mainView(50, 6)
	require.That(t, strings.Contains(rows[0], "◫") && strings.HasPrefix(ansi.Strip(rows[1]), " 下次发送 → cx") && strings.HasPrefix(ansi.Strip(rows[2]), " 运行中") && cursor != nil && cursor.Y == 3, "compact layout displaced the editor", rows, cursor)
	m.chooseRoute(x, "B", "")
	require.That(t, m.handoffHint(x) == "", "hint survived switching back")
	m.chooseRoute(x, "A", "")
	x.snapshot.Meta.Source = "cx"
	require.That(t, m.handoffHint(x) == "", "hint survived arrival on target")
}

func TestNativeRouteLocalChoiceAndFrozenSubmit(t *testing.T) {
	m, x := nativeRouteFixture()
	for _, id := range []string{"A", "B", "A"} {
		require.That(t, m.chooseRoute(x, id, "") == nil && x.meta().SelectedRoute == id && x.snapshot.Meta.SelectedRoute == "B" && x.logicalID == "S" && x.session == "source", "picker touched the session or sent a request", id)
		require.That(t, !(id == "B" && (routedIntent(x, false) != "steer" || routedIntent(x, true) != "followUp")), "switching back disabled native input")
	}
	require.That(t, routedIntent(x, false) == "next" && routedIntent(x, true) == "next", "handoff would steer the previous writer")
	images := []view.Image{{Data: "AQID", MimeType: "image/png"}}
	p := m.submitStep(x, x.meta().SelectedRoute, 7, "next", "question", "question", images).p.(proto.SubmitParams)
	m.chooseRoute(x, "B", "")
	require.That(t, p.LocalRoute && p.Thinking == "high" && p.RouteID == "A" && *p.ExpectedSelectionVersion == 7 && p.Text == "question" && slices.Equal(p.Images, images), p)
}

func TestNativeRouteReattachFromReceipt(t *testing.T) {
	m, x := nativeRouteFixture()
	op := m.submitStep(x, "A", 7, "next", "first", "first", nil).r.op
	m.detachInput(x)
	x.editor.SetValue("unrelated draft")
	x.session, x.ready, x.opening = "", false, true
	other := m.addTab("/other")
	m.cur = other
	s := proto.OperationStatus{LogicalID: "S", TargetLogicalID: "T", OperationID: op, State: "completed", Seq: 8}
	cmd, err := m.response(client.Message{Tag: request{method: proto.MethodOperationsGet, tab: x.id, op: op}, Frame: proto.Frame{Result: raw(s)}})
	require.That(t, err == nil && cmd != nil && x.logicalID == "T" && x.opening && x.session == "" && x.editor.Value() == "unrelated draft" && len(x.uncertain) == 0 && m.cur == other && len(m.tabs) == 2, "failed to reattach only the submitting tab", err)
	// A concurrent open for the source may complete after the receipt lookup.
	_, err = m.response(client.Message{Tag: request{method: proto.MethodSessionOpen, tab: x.id, logicalID: "S"}, Frame: proto.Frame{Result: raw(proto.SessionOpened{Session: proto.SessionInfo{Session: "old", LogicalID: "S"}})}})
	require.That(t, err == nil && x.logicalID == "T" && x.opening && x.session == "", "late source open displaced target", err)
}

func TestNativeRouteEarlyApprovalAndRefusal(t *testing.T) {
	m, x := nativeRouteFixture()
	m.chooseRoute(x, "A", "")
	image := view.Image{Data: "Ag==", MimeType: "image/png"}
	r := m.submitStep(x, "A", 7, "next", "first [image1]", "first [image1]", []view.Image{image}).r
	x.editor.SetValue("new [image1]")
	x.images = []view.Image{{Data: "AQ==", MimeType: "image/png"}}
	s := proto.OperationStatus{LogicalID: "S", TargetLogicalID: "T", OperationID: r.op, State: "send_attempting", Seq: 3}
	require.That(t, event(m, proto.EventSessionOperationChanged, s) != nil && x.logicalID == "T" && x.switchOp == r.op && x.oldSession == "source" && len(x.unsent) == 1, "target unavailable before acknowledgement")
	x.session = "target"
	v := snapshot("target")
	v.Meta.LogicalID = "T"
	v.Meta.PendingOperations = []proto.OperationStatus{s}
	v.Meta.Dialogs = []proto.Dialog{{ID: "approval", Method: "confirm", Title: "Proceed?"}}
	_, err := m.response(client.Message{Tag: request{method: proto.MethodSessionSubscribe, session: "target", tab: x.id}, Frame: proto.Frame{Result: raw(v)}})
	require.That(t, err == nil && x.canAnswer() && x.ask.session == "target" && x.oldSession == "source", "approval was not attached to target", err)
	s.State, s.Reason, s.Seq = "failed", "not_accepted", 8
	cmd, err := m.response(client.Message{Tag: r, Frame: proto.Frame{Result: raw(s)}})
	if err != nil || cmd == nil || x.logicalID != "S" || x.switchOp != "" || x.session != "" || x.ask != nil || x.editor.Value() != "first [image1]\n\nnew [image2]" || len(x.images) != 2 || x.images[0] != image || x.images[1].Data != "AQ==" || x.localRoute != "A" {
		t.Fatal("negative receipt lost submitted or subsequent input", x.editor.Value(), x.images, err)
	}
	require.That(t, event(m, proto.EventSessionOperationChanged, s) == nil && len(x.images) == 2, "duplicate refusal restored draft again")
}

func TestNativeRouteLateRefusalAndStopIsolation(t *testing.T) {
	m, x := nativeRouteFixture()
	m.chooseRoute(x, "A", "")
	first := m.submitStep(x, "A", 7, "next", "first", "first", nil).r
	second := m.submitStep(x, "A", 7, "next", "second", "second", nil).r
	x.operations["prior"] = proto.OperationStatus{OperationID: "prior", LogicalID: "S", State: "accepted"}
	status := proto.OperationStatus{OperationID: first.op, LogicalID: "S", TargetLogicalID: "T", State: "accepted", Seq: 5}
	event(m, proto.EventSessionOperationChanged, status)
	require.That(t, x.runningOperation() == first.op, "source operation leaked into stop target")
	x.editor.SetValue("next draft")
	_, err := m.response(client.Message{Tag: second, Frame: proto.Frame{Error: &proto.Error{Code: proto.CodeUnavailable, Reason: "queue_limit"}}})
	if err != nil || x.editor.Value() != "second\n\nnext draft" || len(x.unsent) != 0 || x.logicalID != "T" {
		t.Fatal("lost delayed queue refusal", x.editor.Value(), err)
	}
}

func TestNativeRouteSourceCancellationAfterSwitch(t *testing.T) {
	m, x := nativeRouteFixture()
	first := m.submitStep(x, "A", 7, "next", "first", "first", nil).r
	next := m.submitStep(x, "A", 7, "next", "second", "second", nil).r
	s := proto.OperationStatus{LogicalID: "S", OperationID: next.op, State: "queued", Seq: 2}
	event(m, proto.EventSessionOperationChanged, s)
	event(m, proto.EventSessionOperationChanged, proto.OperationStatus{
		OperationID: first.op, LogicalID: "S", TargetLogicalID: "T", State: "send_attempting", Seq: 3,
	})
	other := m.addTab(x.cwd)
	other.logicalID = "S"
	m.cur = other
	s.State, s.Seq = "cancelled", 8
	event(m, proto.EventSessionOperationChanged, s)
	require.That(t, other.editor.Value() == "" && x.editor.Value() == "second" && x.logicalID == "T" && x.switchOp == first.op && len(x.unsent) == 1, "source cancellation restored input to the wrong tab")
}

func TestNativeRouteQueuedTransitionOnWire(t *testing.T) {
	m, d, x := boundFixture(t)
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	x.snapshot.Meta.Source, x.snapshot.Meta.SelectedRoute, x.snapshot.Meta.ActiveRoute = "pi", "B", "B"
	x.snapshot.Meta.Busy = true
	x.snapshot.Meta.Intents = []string{"next", "steer", "followUp"}
	x.snapshot.Items = []view.Item{{ID: "prior", Role: "assistant", Text: "old session"}}
	drain(t, m, m.chooseRoute(x, "A", "low"))
	noRequest(t, d)
	d.on(proto.MethodSessionSubmit, replyToSubmit("queued", ""))
	var inputs []proto.OperationStatus
	for _, body := range []string{"one", "two"} {
		x.editor.SetValue(body)
		drain(t, m, m.send(false))
		var p proto.SubmitParams
		f := req(t, d)
		require.NoError(t, json.Unmarshal(f.Params, &p))
		require.That(t, f.Method == proto.MethodSessionSubmit && p.LocalRoute && p.Session == "h" && p.Intent == "next" && p.RouteID == "A" && p.Thinking == "low" && p.Text == body && x.logicalID == "L", f.Method, p)
		inputs = append(inputs, proto.OperationStatus{OperationID: p.OperationID, RouteID: p.RouteID, LogicalID: "L", TargetLogicalID: "T", State: "queued", Seq: 2})
	}
	foreign := inputs[0]
	foreign.OperationID, foreign.State, foreign.Seq = "peer", "accepted", 5
	drain(t, m, event(m, proto.EventSessionOperationChanged, foreign))
	noRequest(t, d)
	require.That(t, x.logicalID == "L" && x.session == "h", "followed another client's receipt")
	x.editor.SetValue("next draft")
	inputs[0].State, inputs[0].Seq = "accepted", 5
	d.on(proto.MethodSessionOpen, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionOpened{Session: proto.SessionInfo{Session: "new", LogicalID: "T"}}, nil
	})
	target := snapshot("new")
	target.Meta.Source, target.Meta.LogicalID, target.Meta.SelectedRoute = "cx", "T", "A"
	target.Meta.ActiveRoute, target.Meta.SelectedThinking = "A", "high"
	panelModels(d, routeRowsFixture()...)
	target.Meta.PendingOperations = slices.Clone(inputs)
	target.Items = []view.Item{{ID: "first", Role: "user", Text: "# Conversation Handoff\n\n## Current Request\none"}}
	d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) { return target, nil })
	drain(t, m, event(m, proto.EventSessionOperationChanged, inputs[0]))
	var open proto.SessionOpenParams
	var sub, unsub proto.SessionRef
	expect(t, d, proto.MethodSessionOpen, &open)
	expect(t, d, proto.MethodSessionSubscribe, &sub)
	expect(t, d, proto.MethodSessionUnsubscribe, &unsub)
	var models proto.SessionRef
	for len(d.requests) > 0 {
		f := req(t, d)
		switch f.Method {
		case proto.MethodSessionCommands, proto.MethodSessionsList:
		case proto.MethodSessionModels:
			require.That(t, models.Session == "", "duplicate route lookup")
			require.NoError(t, json.Unmarshal(f.Params, &models))
		default:
			t.Fatalf("switch sent unexpected request %s", f.Method)
		}
	}
	require.That(t, models.Session == "new", models)
	if open.LogicalID != "T" || sub.Session != "new" || unsub.Session != "h" || len(m.tabs) != 1 || m.cur != x || x.logicalID != "T" || x.session != "new" || x.editor.Value() != "next draft" || x.runningOperation() != inputs[0].OperationID {
		t.Fatal(open, sub, unsub, x.logicalID, x.session, x.editor.Value())
	}
	if len(x.items()) != 1 || x.items()[0].Text != target.Items[0].Text || !strings.Contains(strings.Join(m.queueLines(x, 100), ""), "two") {
		t.Fatal("expected native user message and local queued preview", x.items())
	}
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "h", Revision: 4, Meta: &proto.SessionMeta{Busy: false}}))
	require.That(t, x.snapshot.Revision == target.Revision && x.meta().Busy, "old patch affected target")
	inputs[1].State, inputs[1].Seq = "cancelled", 8
	drain(t, m, event(m, proto.EventSessionOperationChanged, inputs[1]))
	require.That(t, x.editor.Value() == "two\n\nnext draft" && len(x.unsent) == 0, "moved queue lost author input")
	noRequest(t, d)
}
