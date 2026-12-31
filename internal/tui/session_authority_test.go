package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func boundFixture(t *testing.T) (*Model, *fakeDaemon, *tab) {
	t.Helper()
	m, d := modelFixture(t)
	x := m.cur
	x.session, x.logicalID, x.ready = "h", "L", true
	x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", LogicalID: "L", Source: "cx", ActiveRoute: "A"}
	return m, d, x
}

func boundWithModels(t *testing.T) (*Model, *fakeDaemon, *tab) {
	t.Helper()
	m, d, x := boundFixture(t)
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	return m, d, x
}

func replyToSubmit(state, reason string, notDelivered bool) handler {
	return func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SubmitParams](f.Params)
		return proto.OperationStatus{LogicalID: "L", OperationID: p.OperationID, RouteID: p.RouteID, State: state, Reason: reason, NotDelivered: notDelivered}, nil
	}
}

func TestBoundTextAfterPreviewFailure(t *testing.T) {
	m, d, x := boundFixture(t)
	d.on(proto.MethodModelsPreview, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
	drain(t, m, m.requestPreview(x.cwd))
	for range 2 {
		p := nextParams[proto.ModelsPreviewParams](t, d, proto.MethodModelsPreview)
		require.That(t, p.Cwd == x.cwd, p)
	}
	noQueuedRequest(t, d)
	x.snapshot.Meta.Busy, x.snapshot.Meta.SwitchState, x.snapshot.Meta.ActiveRoute = true, "dispatching", ""
	d.on(proto.MethodSessionSubmit, replyToSubmit("completed", "", false))
	// Even plain text needs a confirmed route for the next turn.
	x.editor.SetValue("next text")
	drain(t, m, m.send())
	noQueuedRequest(t, d)
	require.That(t, !x.sending && x.editor.Value() == "next text" && strings.Contains(m.toast.text, "/model"), m.toast)

	// Active text uses the running turn even without a catalog.
	meta := &x.snapshot.Meta
	meta.SwitchState, meta.ActiveRoute, meta.ActiveThinking = "", "A", "high"
	drain(t, m, m.send())
	var p proto.SubmitParams
	viewRequest(t, d, proto.MethodSessionSubmit, &p)
	require.That(t, p.Session == "h" && p.RouteID == "A" && p.Thinking == "high" && p.Speed == "" && p.Text == "next text" && x.editor.Value() == "", p)

	// Missing capabilities cannot authorize an attachment, or pick a route for a new session.
	x.images = []view.Image{{Data: "AQID", MimeType: "image/png"}}
	x.editor.SetValue("[image1]")
	require.That(t, m.send() == nil && x.editor.Value() == "[image1]", "image sent without capabilities")
	drain(t, m, m.newDraft())
	m.cur.editor.SetValue("new session")
	require.That(t, m.send() == nil && m.cur.editor.Value() == "new session", "created without directory")
	noQueuedRequest(t, d)
}

func TestResumeChangedRefreshesScopedFirstPage(t *testing.T) {
	for _, tc := range []struct {
		name        string
		all, hidden bool
	}{{"project", false, false}, {"all", true, false}, {"hidden", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			m, d := modelFixture(t)
			row := func(id string) proto.SessionSummary {
				return proto.SessionSummary{LogicalID: id, Title: "find " + id, Source: "codex"}
			}
			list := func(first, second string) handler {
				return fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{row(first), row(second)}, Next: "page2", Total: 3}, nil)
			}
			d.on(proto.MethodSessionsList, list("cold", "keep"))
			drain(t, m, m.resumeScope(tc.all, tc.hidden))
			scope := proto.SessionsListParams{Hidden: tc.hidden}
			if !tc.all {
				scope.ProjectCwd = m.opts.Cwd
			}
			wantPages(t, d, scope)
			p := m.top()
			scope.Query = "find"
			p.edit.SetValue(scope.Query)
			p.moveTo(m, 1)
			old := request{method: proto.MethodSessionsList, action: actResume, version: p.version, cursor: "page2"}
			d.on(proto.MethodSessionsList, list("keep", "other")) // peer hid (or, in Hidden, restored) cold
			drain(t, m, m.update(historyTick(t, m)))
			wantRefresh(t, d, scope)
			drain(t, m, m.receive(client.Message{Tag: old, Frame: proto.Frame{Result: raw(proto.SessionsListResult{Sessions: []proto.SessionSummary{row("stale")}})}}))
			noQueuedRequest(t, d)
			o, ok := p.chosen()
			require.That(t, ok && o.value == "logical:keep" && p.edit.Value() == "find" && p.version != old.version && p.selected == 0 && len(p.options) == 2 && p.options[1].value == "logical:other" && p.nextPage == "page2", p.options, p.selected, p.edit.Value())
		})
	}
}

func TestColdHideThenPeerRestoreReturnsToSidebar(t *testing.T) {
	m, d := modelFixture(t)
	row := proto.SessionSummary{LogicalID: "cold", Source: "codex", Cwd: m.opts.Cwd, Title: "Cold Codex"}
	listed := fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{row}}, nil)
	d.on(proto.MethodSessionsList, listed)
	openProjectResume(t, m, d)
	press(t, m, key('d', tea.ModCtrl))
	noQueuedRequest(t, d)
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{}, nil))
	press(t, m, key('y'))
	wantHide(t, d, row.LogicalID)
	page := proto.SessionsListParams{ProjectCwd: m.opts.Cwd}
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true}, page)
	visible := func() bool {
		return slices.ContainsFunc(sessionEntries(m), func(e sideEntry) bool { return e.sum.LogicalID == row.LogicalID })
	}
	require.That(t, m.hidden[row.LogicalID] && !visible(), m.hidden, sessionEntries(m))
	press(t, m, key(tea.KeyEsc)) // exercise the ordinary sidebar request alone
	d.on(proto.MethodSessionsList, listed)
	drain(t, m, m.update(historyTick(t, m)))
	wantRefresh(t, d)
	require.That(t, !m.hidden[row.LogicalID] && visible() && len(m.running) == 0, m.hidden, sessionEntries(m), m.running)
	m.hidden[row.LogicalID] = true
	m.openedLive = true
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{}, nil))
	live := proto.SessionsLive{Sessions: []proto.SessionInfo{{Session: "now-live", Status: proto.StatusWorking, LogicalID: row.LogicalID, Cwd: row.Cwd}}}
	tick := debounced[delayedHistory](t, func() tea.Cmd { return event(m, proto.EventSessionsLive, live) })
	drain(t, m, m.update(tick))
	wantRefresh(t, d)
	require.That(t, !m.hidden[row.LogicalID] && visible(), "live visibility lost")
}

func TestFreshMetaReleasesReceiptWithoutResending(t *testing.T) {
	m, d, x := boundWithModels(t)
	d.on(proto.MethodSessionSubmit, replyToSubmit("send_attempting", "", false))
	x.editor.SetValue("old body")
	drain(t, m, m.send())
	var old proto.SubmitParams
	viewRequest(t, d, proto.MethodSessionSubmit, &old)
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "h", Revision: 1}))
	noQueuedRequest(t, d)
	require.That(t, x.operations[old.OperationID].State == "send_attempting", "transcript-only patch dropped receipt")
	x.editor.SetValue("new input")
	d.on(proto.MethodOperationsGet, fixedReply(nil, &proto.Error{Code: proto.CodeNotFound, Message: "missing"}))
	meta := x.meta()
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "h", Revision: 2, Meta: &meta}))
	var ref proto.OperationRef
	viewRequest(t, d, proto.MethodOperationsGet, &ref)
	require.That(t, ref.OperationID == old.OperationID && len(x.operations) == 0 && !strings.Contains(strings.Join(m.extraLines(x, 100), ""), "排队") && x.editor.Value() == "new input", ref, x.operations, x.editor.Value())
	mustNotContain(t, m, "核对回执", "送达情况未知", old.OperationID)
	press(t, m, key('r', tea.ModAlt))
	viewRequest(t, d, proto.MethodOperationsGet, &ref)
	require.That(t, ref.OperationID == old.OperationID && x.editor.Value() == "new input", ref, x.editor.Value())
	mustNotContain(t, m, "核对回执", "回执不可用", old.OperationID)
	noQueuedRequest(t, d)
	// Other lookup failures must still surface on explicit inspection.
	d.on(proto.MethodOperationsGet, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable, Message: "offline"}))
	press(t, m, key('r', tea.ModAlt))
	viewRequest(t, d, proto.MethodOperationsGet, &ref)
	mustContain(t, m, "回执不可用", "offline")
	mustNotContain(t, m, "核对回执")
	d.on(proto.MethodSessionSubmit, replyToSubmit("completed", "", false))
	drain(t, m, m.send())
	var next proto.SubmitParams
	viewRequest(t, d, proto.MethodSessionSubmit, &next)
	require.That(t, next.OperationID != old.OperationID && next.Text == "new input" && next.Session == "h", next)
	// The terminal event may follow the meta and the unsuccessful lookup.
	failed := proto.OperationStatus{LogicalID: "L", OperationID: old.OperationID, State: "failed", NotDelivered: true, Reason: "writer_unavailable"}
	for range 2 {
		drain(t, m, event(m, proto.EventSessionOperationChanged, failed))
	}
	require.That(t, x.editor.Value() == "old body" && len(x.unsent)+len(x.uncertain) == 0, x.editor.Value(), x.unsent, x.uncertain)
	noQueuedRequest(t, d)
}

func TestMissingReceiptDoesNotHideKnownUnknown(t *testing.T) {
	m, d, x := boundWithModels(t)
	d.on(proto.MethodSessionSubmit, replyToSubmit("send_attempting", "", false))
	x.editor.SetValue("draft")
	drain(t, m, m.send())
	p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
	op := proto.OperationStatus{LogicalID: "L", OperationID: p.OperationID, State: "unknown", Seq: 2}
	drain(t, m, event(m, proto.EventSessionOperationChanged, op))
	d.on(proto.MethodOperationsGet, fixedReply(nil, &proto.Error{Code: proto.CodeNotFound}))
	meta := x.meta()
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "h", Revision: 1, Meta: &meta}))
	ref := nextParams[proto.OperationRef](t, d, proto.MethodOperationsGet)
	require.That(t, ref.OperationID == p.OperationID && x.latest[p.OperationID].State == "unknown" && x.editor.Value() == "draft", ref, x.latest)
	require.That(t, m.canReviewReceipts(x), "lookup miss lost Alt+R")
	mustNotContain(t, m, "核对回执", "回执不可用")
	noQueuedRequest(t, d)
}

func TestMissingReceiptBeforeMetaRefresh(t *testing.T) {
	m, d, x := boundWithModels(t)
	d.on(proto.MethodSessionSubmit, fixedReply(nil, &proto.Error{Code: proto.CodeUnknown}))
	x.editor.SetValue("draft")
	drain(t, m, m.send())
	p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
	mustContain(t, m, "送达情况未知", "草稿已恢复", "未自动重发")
	mustNotContain(t, m, "核对回执", p.OperationID)
	m.toast = toast{}
	d.on(proto.MethodOperationsGet, fixedReply(nil, &proto.Error{Code: proto.CodeNotFound}))
	press(t, m, key('r', tea.ModAlt))
	ref := nextParams[proto.OperationRef](t, d, proto.MethodOperationsGet)
	require.That(t, ref.OperationID == p.OperationID && x.editor.Value() == "draft", ref)
	mustNotContain(t, m, "核对回执", "回执不可用", p.OperationID)
	// A subsequent real receipt remains inspectable without another notification.
	op := proto.OperationStatus{LogicalID: "L", OperationID: p.OperationID, State: "unknown", Seq: 1}
	drain(t, m, event(m, proto.EventSessionOperationChanged, op))
	require.That(t, m.canReviewReceipts(x) && m.toast.text == "", m.toast)
	mustNotContain(t, m, "核对回执", p.OperationID)
	noQueuedRequest(t, d)
}

func TestOwnUnknownReceiptWarnsOnce(t *testing.T) {
	for _, state := range []string{"unknown", "accepted", "acknowledged"} {
		t.Run(state, func(t *testing.T) {
			m, d, x := boundWithModels(t)
			d.on(proto.MethodSessionSubmit, fixedReply(nil, &proto.Error{Code: proto.CodeUnknown}))
			x.editor.SetValue("body")
			m.send()()
			p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
			op := proto.OperationStatus{LogicalID: "L", OperationID: p.OperationID, State: state, Seq: 1}
			if state == "accepted" {
				op.Reason = "terminal_unknown"
			}
			drain(t, m, event(m, proto.EventSessionOperationChanged, op))
			if state == "accepted" {
				mustContain(t, m, "轮次结果未知", "未自动重发")
				require.That(t, x.editor.Value() == "", "accepted input restored")
			} else {
				mustContain(t, m, "送达情况未知", "草稿已恢复", "未自动重发")
				require.That(t, x.editor.Value() == "body", "uncertain input not restored")
			}
			require.That(t, m.toast.level == levelWarning && m.top() == nil, m.toast)
			x.setDraft("newer")
			m.toast = toast{}
			drain(t, m, event(m, proto.EventSessionOperationChanged, op))
			select {
			case reply := <-m.conn.Events():
				drain(t, m, m.receive(reply))
			case <-time.After(2 * time.Second):
				t.Fatal("missing submit reply")
			}
			require.That(t, !x.sending && !x.pendingInput(), "old unknown is not an in-flight send")
			if state == "unknown" {
				op.State, op.Seq = "accepted", 2
				drain(t, m, event(m, proto.EventSessionOperationChanged, op))
			}
			op.State, op.Seq = "acknowledged", 3
			drain(t, m, event(m, proto.EventSessionOperationChanged, op))
			require.That(t, m.toast.text == "" && x.editor.Value() == "newer", m.toast)
			mustNotContain(t, m, "核对回执", p.OperationID)
			noQueuedRequest(t, d)
		})
	}
}

func TestDrainKeepsLatestRecoveredDraft(t *testing.T) {
	for _, outcome := range []string{"failed", "error", "unknown"} {
		t.Run(outcome, func(t *testing.T) {
			m, d, x := boundWithModels(t)
			d.on(proto.MethodSessionSubmit, replyToSubmit("send_attempting", "", false))
			x.setDraft("older")
			drain(t, m, m.send())
			first := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
			d.on(proto.MethodSessionSubmit, replyToSubmit(outcome, "not_accepted", outcome == "failed"))
			if outcome == "error" {
				d.on(proto.MethodSessionSubmit, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable, NotDelivered: true}))
			}
			const draft = "newer [image1]"
			x.setDraft(draft)
			x.images, x.handoffDraft = []view.Image{imgB}, true
			require.That(t, m.send()() == nil)
			nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
			m.manualPump = false
			m.update(localFailure{m.generation, request{method: proto.MethodSessionsList}, errors.New("timeout")})
			m.update(m.next()()) // The newest submit reply restores its own input.
			require.That(t, x.editor.Value() == draft && !x.sending)
			m.update(m.next()()) // EOF must not replace it with the older uncertain body.
			require.That(t, x.editor.Value() == draft && x.handoffDraft && slices.Equal(x.images, []view.Image{imgB}), "EOF overwrote latest recovery", x.editor.Value())
			require.That(t, x.uncertain[first.OperationID].draft == "older")
			m.operationUpdate(x, proto.OperationStatus{LogicalID: "L", OperationID: first.OperationID, State: "failed", NotDelivered: true})
			require.That(t, x.editor.Value() == "older", "late proven refusal lost")
			noQueuedRequest(t, d)
		})
	}
}

func TestDrainPreservesPluginReplyOwner(t *testing.T) {
	m, d, x := boundFixture(t)
	x.snapshot.Meta.Actions = proto.SessionActions{Compact: true, CompactInstructions: true}
	m.setPluginCommands([]string{"demo.run"})
	d.on(proto.MethodPluginsRun, fixedReply(proto.PluginRunResult{Editor: "old result"}, nil))
	x.setDraft("/demo.run first")
	require.That(t, m.send()() == nil)
	p := nextParams[proto.PluginRunParams](t, d, proto.MethodPluginsRun)
	pending := x.pendingPlugin
	require.That(t, pending != nil && p.Args == "first")

	m.update(localFailure{m.generation, request{method: proto.MethodSessionsList}, errors.New("timeout")})
	require.That(t, m.draining != nil)
	for _, draft := range []string{"/demo.run second", "/compact keep"} {
		x.setDraft(draft)
		m.send()
		require.That(t, x.editor.Value() == draft && x.pendingPlugin == pending, "unsent command took the editor", draft)
	}
	msg, ok := <-m.draining
	require.That(t, ok)
	m.update(wireMsg{gen: m.generation, Message: msg})
	require.That(t, x.pendingPlugin == nil && x.editor.Value() == "/compact keep", "lost queued plugin reply")
	noQueuedRequest(t, d)
}

func TestDrainKeepsUnsentDialog(t *testing.T) {
	m, d, x := boundFixture(t)
	x.snapshot.Meta.Dialogs = []proto.Dialog{{ID: "q", Method: "input", Title: "Prompt"}}
	m.syncDialogs()
	ask := x.ask
	require.That(t, ask != nil)
	m.update(localFailure{m.generation, request{method: proto.MethodSessionsList}, errors.New("timeout")})
	m.answerValue(x.session, "q", "answer")
	require.That(t, x.ask == ask && !m.answered[dialogKey(x.session, "q")], "hid an unsent answer")
	noQueuedRequest(t, d)
}

func TestDrainBindsWithoutSubscribing(t *testing.T) {
	m, d, x := routedFixture(t)
	x.draftRoute = "A"
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	x.setDraft("first")
	m.send()
	require.That(t, x.creating && x.sending)
	m.update(localFailure{m.generation, request{method: proto.MethodSessionsList}, errors.New("timeout")})
	r := request{method: proto.MethodSessionNew, tab: x.id, action: actCreate, draft: "first"}
	opened := proto.SessionOpened{Session: proto.SessionInfo{Session: "h", LogicalID: "L", Source: "cx"}}
	m.update(wireMsg{gen: m.generation, Message: client.Message{Tag: r, Frame: proto.Frame{Result: raw(opened)}}})
	require.That(t, x.session == "h" && x.logicalID == "L" && !x.subscribing, "started a subscription after writes stopped")
	m.update(wireMsg{gen: m.generation, closed: true})
	require.That(t, x.editor.Value() == "first" && !x.sending && len(x.operations) == 0)
	noQueuedRequest(t, d)
}

func TestDrainDefersReceiptLookup(t *testing.T) {
	m, d, x := boundFixture(t)
	x.operations = map[string]proto.OperationStatus{"id": {OperationID: "id", State: "unknown"}}
	x.uncertain = map[string]echo{"id": {op: "id", draft: "original"}}
	m.update(localFailure{m.generation, request{method: proto.MethodSessionsList}, errors.New("timeout")})
	before := m.toast
	m.reconcileOperations(x)
	require.That(t, m.toast == before && len(x.operations) == 0, "tried a lookup during drain", m.toast)
	require.That(t, x.uncertain["id"].draft == "original" && x.needsReceipt("id"), "lost receipt on reconnect")
	noQueuedRequest(t, d)
}

func TestDrainBeforeFirstSubmit(t *testing.T) {
	m, d, x := routedFixture(t)
	x.draftRoute = "A"
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	x.setDraft("first [image1]")
	x.images = []view.Image{imgA}
	m.send()
	input := x.setupInput()
	require.That(t, input != nil)
	info := proto.SessionInfo{Session: "h", LogicalID: "L", Source: "cx"}
	x.creating = false
	m.created(request{draft: input.draft}, x, info)
	r := request{method: proto.MethodSessionSubscribe, tab: x.id, session: info.Session, logicalID: info.LogicalID, action: actCreate, input: input, draft: input.draft}
	m.update(localFailure{m.generation, request{method: proto.MethodSessionsList}, errors.New("timeout")})
	m.update(wireMsg{gen: m.generation, Message: client.Message{Tag: r, Frame: proto.Frame{Result: raw(proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: info}})}}})
	require.That(t, x.ready && x.sendingOp == "" && input.op == "", "registered a submit after writes stopped", x.sendingOp)
	m.update(wireMsg{gen: m.generation, closed: true})
	require.That(t, x.editor.Value() == input.draft && slices.Equal(x.images, []view.Image{imgA}) && !x.sending)
	require.That(t, len(x.unsent)+len(x.operations)+len(x.uncertain) == 0, "phantom receipt for unsent input")
	mustContain(t, m, "提交前断线")
	noQueuedRequest(t, d)
}

func TestOrderedAcceptanceBeforeLocalFailure(t *testing.T) {
	for _, stage := range []string{"buffered", "dequeued", "switch"} {
		t.Run(stage, func(t *testing.T) {
			m, d, x := boundWithModels(t)
			d.on(proto.MethodSessionSubmit, replyToSubmit("accepted", "", false))
			x.setDraft("delivered")
			require.That(t, m.send()() == nil) // Ordered has already published the reply.
			p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
			m.manualPump = false
			gen := m.generation
			next := m.next()
			var ack tea.Msg
			if stage == "dequeued" {
				ack = next()
			}
			// A different command can time out before Bubble Tea applies the ACK.
			m.update(localFailure{gen, request{method: proto.MethodSessionsList}, errors.New("timeout")})
			m.update(localFailure{gen, request{method: proto.MethodSessionSubmit}, errors.New("write failed")})
			require.That(t, m.conn == nil && m.generation == gen && x.editor.Value() == "", "local failure overtook ACK", x.editor.Value())
			if stage == "switch" {
				key := m.daemonKey()
				m.switchDaemon("other", false, "ws://other.test", m.dial)
				require.That(t, m.generation == gen && m.daemonKey() == key && m.cur == x, "switched before applying queued ACK")
			}
			if ack == nil {
				ack = next()
			}
			m.update(ack)
			require.That(t, x.operations[p.OperationID].State == "accepted" && !x.sending, x.operations)
			eof := m.next()().(wireMsg)
			require.That(t, eof.closed && eof.gen == gen)
			m.update(eof)
			require.That(t, m.generation == gen+1 && x.editor.Value() == "" && len(x.uncertain) == 0, x.editor.Value())
			m.update(localFailure{gen, request{method: proto.MethodSessionSubmit}, errors.New("stale")})
			m.update(eof) // A stale close cannot start another reconnect either.
			require.That(t, m.generation == gen+1, "reconnected twice")
			if stage == "switch" {
				m.manualPump = true
				m.switchDaemon("other", false, "ws://other.test", m.dial)
				require.That(t, m.cur != x && m.generation == gen+2 && x.editor.Value() == "", "could not switch cleanly after EOF")
			}
			noQueuedRequest(t, d)
		})
	}
}

func TestUnknownReceiptBeforeTransportFailure(t *testing.T) {
	m, d, x := boundWithModels(t)
	x.editor.SetValue("original")
	m.send()()
	p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
	op := proto.OperationStatus{LogicalID: "L", OperationID: p.OperationID, State: "unknown"}
	drain(t, m, event(m, proto.EventSessionOperationChanged, op))
	mustContain(t, m, "送达情况未知")
	require.That(t, x.editor.Value() == "original", x.editor.Value())
	x.setDraft("edited")
	m.toast = toast{}
	r := request{method: proto.MethodSessionSubmit, session: x.session, tab: x.id, op: p.OperationID}
	_ = m.update(localFailure{m.generation, r, errors.New("lost reply")}) // don't run reconnect
	require.That(t, m.conn == nil && m.toast.text == "" && x.editor.Value() == "edited", m.toast)
}

func TestUnknownReceiptAfterSnapshotAndExplicitRefusal(t *testing.T) {
	m, d, x := boundWithModels(t)
	d.on(proto.MethodSessionSubmit, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable, NotDelivered: true}))
	x.editor.SetValue("original")
	m.send()()
	p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
	op := proto.OperationStatus{LogicalID: "L", OperationID: p.OperationID, State: "unknown", Seq: 1}
	meta := x.meta()
	meta.PendingOperations = []proto.OperationStatus{op}
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "h", Revision: 1, Meta: &meta}))
	drain(t, m, event(m, proto.EventSessionOperationChanged, op))
	mustContain(t, m, "送达情况未知", "草稿已恢复")
	require.That(t, x.sending && x.editor.Value() == "original", "still awaiting the submit reply")
	x.setDraft("edited after uncertainty")
	m.toast = toast{}
	select {
	case reply := <-m.conn.Events():
		drain(t, m, m.receive(reply))
	case <-time.After(2 * time.Second):
		t.Fatal("missing submit reply")
	}
	require.That(t, !x.sending && x.editor.Value() == "original" && len(x.uncertain) == 0, m.toast)
	mustContain(t, m, "草稿已恢复", proto.CodeUnavailable)
	noQueuedRequest(t, d)
}

func TestLateSubmitReplyDoesNotOwnNewInput(t *testing.T) {
	m, d, x := boundWithModels(t)
	d.on(proto.MethodSessionSubmit, replyToSubmit("accepted", "", false))
	x.editor.SetValue("first")
	msg := m.send()()
	require.That(t, msg == nil, msg)
	first := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
	meta := x.meta()
	meta.PendingOperations = []proto.OperationStatus{{OperationID: first.OperationID, LogicalID: "L", State: "accepted"}}
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "h", Revision: 1, Meta: &meta}))
	meta.PendingOperations = nil
	drain(t, m, event(m, proto.EventSessionPatch, proto.Patch{Session: "h", Revision: 2, Meta: &meta}))
	x.editor.SetValue("second")
	next := m.send()
	require.That(t, next != nil && x.sending && x.sendingOp != first.OperationID, "ended run still owns composer")
	select {
	case old := <-m.conn.Events():
		drain(t, m, m.receive(old))
	case <-time.After(2 * time.Second):
		t.Fatal("missing first submit reply")
	}
	require.That(t, x.sending && len(x.echoes) == 1 && x.echoes[0].text == "second" && len(x.operations) == 1, "late receipt replaced new input", x.operations)
	drain(t, m, next)
	var p proto.SubmitParams
	viewRequest(t, d, proto.MethodSessionSubmit, &p)
	require.That(t, p.Text == "second" && p.OperationID != first.OperationID, p)
}

func TestDeliveredFailuresDoNotRestoreBody(t *testing.T) {
	checkFailedSubmitDraft(t, "already delivered", "", false, "interrupted", "turn_failed")
}

func TestSubmitUnwrittenRestoresBody(t *testing.T) {
	const body = "  body unchanged  "
	checkFailedSubmitDraft(t, body, body, true,
		"not_accepted", "writer_unavailable", "writer_closed", "binding_changed", "route_unavailable",
		"history_unavailable", "cleanup_pending", "preparation_failed", "writer_busy", "settings_unconfirmed",
		"unsupported_thinking", "unsupported_speed", "active_route_mismatch", "model_catalog_timeout", "model_catalog_unavailable")
}

func checkFailedSubmitDraft(t *testing.T, body, want string, notDelivered bool, reasons ...string) {
	t.Helper()
	for _, reason := range reasons {
		t.Run(reason, func(t *testing.T) {
			m, d, x := boundWithModels(t)
			d.on(proto.MethodSessionSubmit, replyToSubmit("failed", reason, notDelivered))
			x.editor.SetValue(body)
			drain(t, m, m.send())
			viewRequest(t, d, proto.MethodSessionSubmit, nil)
			got := x.editor.Value()
			require.Thatf(t, got == want && len(x.unsent) == 0 && len(x.uncertain) == 0 && len(x.operations) == 0, "draft = %q, want %q; unsent = %d; operations = %v", got, want, len(x.unsent), x.operations)
		})
	}
}
