package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestResumeDeleteConfirmationAndFrame(t *testing.T) {
	for _, tc := range []struct {
		name   string
		row    proto.SessionSummary
		reason string
	}{
		{"file wins", proto.SessionSummary{File: "/project/session.jsonl", NativeDelete: true}, ""},
		{"native", proto.SessionSummary{NativeDelete: true}, ""},
		{"native refusal shows archive tip", proto.SessionSummary{NativeDelete: true}, "hide_only"},
		{"logical archive", proto.SessionSummary{}, ""},
		{"referenced Codex declines archive", proto.SessionSummary{DeleteAll: "members"}, "delete_referenced"},
		{"delete all confirms archive", proto.SessionSummary{DeleteAll: "confirmed-set"}, "hide_only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d := modelFixture(t)
			row := tc.row
			row.LogicalID, row.Title = "id", "sample"
			d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{row}}, nil))
			if tc.reason != "" {
				d.on(proto.MethodSessionsDelete, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable, Reason: tc.reason}))
			}
			p := openProjectResume(t, m, d)
			press(t, m, key('d', tea.ModCtrl))
			if row.NativeDelete || row.DeleteAll != "" {
				expect(t, d, proto.MethodSessionsDeletePreview, nil)
			}
			noQueuedRequest(t, d)
			switch {
			case row.NativeDelete:
				mustContain(t, m, "永久删除")
			case row.DeleteAll != "":
				mustContain(t, m, "全部原生会话", "子线程")
			default:
				mustContain(t, m, "保留原生历史")
			}
			if row.NativeDelete || row.DeleteAll != "" {
				press(t, m, key('y'))
				want := proto.SessionsDeleteParams{LogicalID: row.LogicalID, DeleteAll: row.DeleteAll}
				if row.File != "" {
					want = proto.SessionsDeleteParams{File: row.File}
				}
				var got proto.SessionsDeleteParams
				viewRequest(t, d, proto.MethodSessionsDelete, &got)
				require.Thatf(t, got == want, "got %+v, want %+v", got, want)
				if row.NativeDelete {
					if tc.reason != "" {
						require.That(t, m.top() == p && strings.Contains(m.toast.text, "只能归档"), m.toast)
					}
					return
				}
				mustContain(t, m, "仅归档")
				if tc.reason == "delete_referenced" {
					mustContain(t, m, "分支")
					press(t, m, key('n'))
					noQueuedRequest(t, d)
					return
				}
				press(t, m, key('y'))
			} else {
				press(t, m, key('y'))
			}
			wantHide(t, d, row.LogicalID)
			page := proto.SessionsListParams{ProjectCwd: m.opts.Cwd}
			wantPages(t, d, proto.SessionsListParams{ByLastUser: true}, page)
		})
	}
}

func TestLogicalLiveHideRefreshAndRestore(t *testing.T) {
	m, d := modelFixture(t)
	m.openedLive = true
	row := proto.SessionInfo{Session: "live", LogicalID: "hidden-id", Cwd: m.opts.Cwd}
	x := m.cur
	x.session, x.logicalID, x.ready = row.Session, row.LogicalID, true
	m.acceptLive([]proto.SessionInfo{row})
	require.That(t, len(sessionEntries(m)) == 1, "missing ordinary live row")
	row.Hidden = true
	m.acceptLive([]proto.SessionInfo{row})
	require.That(t, len(sessionEntries(m)) == 0, "live hidden flag ignored")
	row.Hidden = false
	m.acceptLive([]proto.SessionInfo{row})
	m.recent = nil
	d.on(proto.MethodSessionsList, archivedRow(proto.SessionSummary{LogicalID: row.LogicalID, Cwd: row.Cwd, Title: "same title"}))
	p := openProjectResume(t, m, d)
	old := p.version
	drain(t, m, m.askDelete(target{session: row.Session, logicalID: row.LogicalID}))
	mustContain(t, m, "/resume", "已归档")
	noQueuedRequest(t, d)
	press(t, m, key('y'))
	wantHide(t, d, row.LogicalID)
	sub := nextParams[proto.SessionRef](t, d, proto.MethodSessionUnsubscribe)
	require.That(t, sub.Session == row.Session, sub)
	project := proto.SessionsListParams{ProjectCwd: m.opts.Cwd}
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true}, project)
	require.Thatf(t, p.version != old && m.top() == p && strings.Contains(m.toast.text, "已归档，原生历史保留") && m.byID(x.id) == nil, "hide result: %v %v", m.top(), m.toast)
	require.That(t, len(sessionEntries(m)) == 0 && m.hidden[row.LogicalID], "missing hide overlay while awaiting live refresh")
	hidden := row
	hidden.Hidden = true
	m.acceptLive([]proto.SessionInfo{hidden})
	require.That(t, len(sessionEntries(m)) == 0 && !m.hidden[row.LogicalID], "authoritative hidden row did not replace the overlay")
	press(t, m, key(tea.KeyTab), key(tea.KeyTab))
	wantPages(t, d, proto.SessionsListParams{}, proto.SessionsListParams{Hidden: true})
	require.That(t, p.hidden && p.scopeAll, "archive group not selected")
	mustContain(t, m, "已归档")
	d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: row}, nil))
	press(t, m, key(tea.KeyEnter))
	ref := nextParams[proto.LogicalRef](t, d, proto.MethodSessionsRestore)
	require.That(t, ref.LogicalID == row.LogicalID, ref)
	wantList(t, d, proto.SessionsListParams{ByLastUser: true})
	opened := nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen)
	wantList(t, d, proto.SessionsListParams{LogicalIDs: []string{row.LogicalID}})
	wantSubscription(t, d, row.Session)
	require.That(t, opened.LogicalID == row.LogicalID && opened.File == "" && len(sessionEntries(m)) == 1 && m.cur.logicalID == row.LogicalID, "restore/open mismatch")
}

func TestResumeCursorAndListChanged(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SessionsListParams](f.Params)
		if p.Cursor != "" {
			return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "list_changed"}
		}
		return proto.SessionsListResult{Next: "more", Sessions: []proto.SessionSummary{{LogicalID: "first"}}}, nil
	})
	p := openProjectResume(t, m, d)
	first := proto.SessionsListParams{ProjectCwd: m.opts.Cwd}
	more := proto.SessionsListParams{ProjectCwd: m.opts.Cwd, Cursor: "more"}
	old := p.version
	// ^L no longer pages the resume list; only scrolling does.
	press(t, m, key('l', tea.ModCtrl))
	noQueuedRequest(t, d)
	require.That(t, p.version == old && len(p.options) == 1 && m.top() == p, "^L acted on the resume list")
	press(t, m, key(tea.KeyDown))
	wantPages(t, d, more, first)
	require.That(t, p.version != old && p.nextPage == "more" && len(p.options) == 1, "did not restart list")
	d.on(proto.MethodSessionsList, fixedReply(proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "page2"}}}, nil))
	press(t, m, key(tea.KeyDown))
	wantPages(t, d, more)
	require.That(t, len(p.options) == 2 && p.options[1].data.(proto.SessionSummary).LogicalID == "page2", p.options)
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	ref := nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen)
	require.That(t, ref == (proto.SessionOpenParams{LogicalID: "page2"}), ref)
	wantSubscription(t, d, "page2")
}

func wantSubscription(t *testing.T, d *fakeDaemon, session string) {
	t.Helper()
	for _, method := range []string{proto.MethodSessionSubscribe, proto.MethodSessionModels} {
		got := nextParams[proto.SessionRef](t, d, method)
		require.That(t, got.Session == session, method, got)
	}
	noQueuedRequest(t, d)
}

// Creation may succeed even though subscription cannot authorize the first send.
func rejectFirstSend(t *testing.T, m *Model, d *fakeDaemon, info proto.SessionInfo) {
	t.Helper()
	m.cur.draftRoute = "A"
	m.previews[m.cur.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	d.on(proto.MethodSessionNew, fixedReply(proto.SessionOpened{Session: info}, nil))
	drain(t, m, m.send())
	created := nextParams[proto.SessionNewParams](t, d, proto.MethodSessionNew)
	require.That(t, created.RouteID == "A" && created.Cwd == m.opts.Cwd, created)
	wantList(t, d, proto.SessionsListParams{ByLastUser: true})
	nextParams[proto.DirsParams](t, d, proto.MethodSessionsDirs)
	var sub proto.SessionRef
	viewRequest(t, d, proto.MethodSessionSubscribe, &sub)
	require.That(t, sub.Session == info.Session, sub)
}

func TestRoutedFirstSubscribeFailure(t *testing.T) {
	m, d, x := routedFixture(t)
	info := proto.SessionInfo{Session: "h", LogicalID: "L", Source: "cx"}
	d.on(proto.MethodSessionSubscribe, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable}))
	x.editor.SetValue("first [image1]")
	x.images = []view.Image{{MimeType: "image/png", Data: "AQID"}}
	rejectFirstSend(t, m, d, info)
	require.That(t, x.editor.Value() == "first [image1]" && len(x.images) == 1 && len(x.operations) == 0 && len(x.unsent) == 0, "phantom submit or lost draft")
	d.on(proto.MethodSessionSubscribe, fixedReply(proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: info}}, nil))
	drain(t, m, m.subscribe(x))
	viewRequest(t, d, proto.MethodSessionSubscribe, nil)
	d.on(proto.MethodSessionSubmit, func(f proto.Frame) (any, *proto.Error) {
		p, _ := decode[proto.SubmitParams](f.Params)
		return proto.OperationStatus{LogicalID: info.LogicalID, OperationID: p.OperationID, State: "accepted"}, nil
	})
	drain(t, m, m.send())
	var p proto.SubmitParams
	viewRequest(t, d, proto.MethodSessionSubmit, &p)
	require.That(t, p.Text == "first [image1]" && len(p.Images) == 1 && p.OperationID != "" && x.operations[p.OperationID].State == "accepted" && len(x.unsent) == 0, p)
}

func TestFirstSubscribeRejectsChangedOwner(t *testing.T) {
	m, d, x := routedFixture(t)
	info := proto.SessionInfo{Session: "h", LogicalID: "L", Source: "cx"}
	changed := info
	changed.Source = "pi"
	d.on(proto.MethodSessionSubscribe, fixedReply(proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: changed}}, nil))
	x.editor.SetValue("confirm route")
	rejectFirstSend(t, m, d, info)
	require.That(t, x.editor.Value() == "confirm route" && len(x.operations) == 0 && !x.sending, "submitted against changed owner")
}

func TestFirstSubscribeRejectsLostAuthority(t *testing.T) {
	for _, reason := range []string{"identity", "read-only", "unavailable"} {
		t.Run(reason, func(t *testing.T) {
			m, d, x := routedFixture(t)
			info := proto.SessionInfo{Session: "h", LogicalID: "L", Source: "cx"}
			meta := proto.SessionMeta{SessionInfo: info}
			switch reason {
			case "identity":
				meta.LogicalID = "other"
			case "read-only":
				meta.ReadOnly = true
			case "unavailable":
				meta.Availability = "unavailable"
			}
			d.on(proto.MethodSessionSubscribe, fixedReply(proto.Snapshot{Meta: meta}, nil))
			x.editor.SetValue("keep")
			rejectFirstSend(t, m, d, info)
			noQueuedRequest(t, d)
			require.That(t, x.editor.Value() == "keep" && !x.sending && len(x.echoes) == 0 && len(x.operations) == 0)
		})
	}
}

func TestHideWithPendingInputKeepsBothTabs(t *testing.T) {
	m, d := modelFixture(t)
	x := m.cur
	x.session, x.logicalID = "h", "L"
	x.unsent = map[string]echo{"registered": {draft: "input"}}
	other := m.addTab(x.cwd)
	other.explicit = true
	drain(t, m, m.activate(other))
	drain(t, m, m.askDelete(target{logicalID: x.logicalID}))
	noQueuedRequest(t, d)
	press(t, m, key('y'))
	wantHide(t, d, "L")
	wantPages(t, d, proto.SessionsListParams{ByLastUser: true})
	mustContain(t, m, "待决输入")
	press(t, m, key('n'))
	require.That(t, m.cur == other && m.byID(x.id) == x && x.unsent["registered"].draft == "input" && m.hidden[x.logicalID], "closed or lost another tab")
	m.dropConnection()
	require.That(t, !m.hidden[x.logicalID], "visibility survived new connection")
	noQueuedRequest(t, d)
}

func TestUnsequencedAcknowledgementSupersedesPendingSnapshot(t *testing.T) {
	m, d := modelFixture(t)
	x := m.cur
	x.session, x.logicalID, x.ready = "h", "L", true
	o := proto.OperationStatus{LogicalID: "L", OperationID: "op", State: "accepted", Reason: "terminal_unknown"}
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{o}
	o.State = "acknowledged"
	drain(t, m, event(m, proto.EventSessionOperationChanged, o))
	require.That(t, !m.canReviewReceipts(x), "acknowledged receipt still actionable")
	press(t, m, key('r', tea.ModAlt))
	require.That(t, m.top() == nil && !strings.Contains(strings.Join(m.extraLines(x, 80), ""), "结果未知"), "acknowledged still unresolved")
	noQueuedRequest(t, d)
}

func TestRoutedReceiptOrderingAndSendGate(t *testing.T) {
	m, d := modelFixture(t)
	x := m.cur
	x.session, x.logicalID, x.ready = "h", "L", true
	x.nextRouteID, x.snapshot.Meta.Source = "A", "cx"
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	o := proto.OperationStatus{OperationID: "op", LogicalID: "L", State: "accepted", Reason: "terminal_unknown", Seq: 1}
	x.operations = map[string]proto.OperationStatus{"op": o}
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{o}
	ack := o
	ack.State, ack.Seq = "acknowledged", 3
	drain(t, m, event(m, proto.EventSessionOperationChanged, ack))
	drain(t, m, event(m, proto.EventSessionOperationChanged, o))
	press(t, m, key('r', tea.ModAlt))
	noQueuedRequest(t, d)
	require.That(t, m.top() == nil && !operationOutstanding(ack) && x.orderedStatus(o).State == "acknowledged" && len(x.operations) == 0, "stale or acknowledgeable state")
	x.editor.SetValue("manual")
	drain(t, m, m.send())
	viewRequest(t, d, proto.MethodSessionSubmit, nil)
	ack.State, ack.Reason, ack.Seq = "failed", "interrupted", 4
	drain(t, m, event(m, proto.EventSessionOperationChanged, ack))
	require.That(t, strings.Contains(m.toast.text, "轮次被中断（输入已送达，未重发）"), m.toast)
	m.toast = toast{}
	drain(t, m, event(m, proto.EventSessionOperationChanged, ack))
	require.That(t, m.toast.text == "", "repeated interruption warning", m.toast)
	noQueuedRequest(t, d)
}

func TestRoutedPredispatchRefusalAndUncertainty(t *testing.T) {
	for _, test := range []struct {
		code, reason string
		known        bool
	}{{proto.CodeUnavailable, "reconciliation_required", true}, {proto.CodeUnknown, "reconciliation_required", false}, {proto.CodeUnavailable, "binding_closing", true}, {proto.CodeUnavailable, "identity_pending", true}, {proto.CodeUnavailable, "binding_changed", true}, {proto.CodeUnavailable, "history_unavailable", true}, {proto.CodeNotFound, "", true}, {proto.CodeUnknown, "", false}} {
		t.Run(test.code+test.reason, func(t *testing.T) {
			m, d, x := boundFixture(t)
			m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
			d.on(proto.MethodSessionSubmit, fixedReply(nil, &proto.Error{Code: test.code, Reason: test.reason, NotDelivered: test.known}))
			info := x.meta()
			d.on(proto.MethodSessionOpen, fixedReply(proto.SessionOpened{Session: info.SessionInfo}, nil))
			d.on(proto.MethodSessionSubscribe, fixedReply(proto.Snapshot{Meta: info}, nil))
			x.editor.SetValue("manual")
			send := func() string {
				t.Helper()
				drain(t, m, m.send())
				p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
				require.That(t, p.OperationID != "" && p.Text == "manual" && p.Session == "h", p)
				if test.code == proto.CodeNotFound {
					open := nextParams[proto.SessionOpenParams](t, d, proto.MethodSessionOpen)
					sub := nextParams[proto.SessionRef](t, d, proto.MethodSessionSubscribe)
					require.That(t, open.LogicalID == "L" && open.File == "" && sub.Session == "h", open, sub)
				}
				noQueuedRequest(t, d)
				return p.OperationID
			}
			id := send()
			_, tracked := x.operations[id]
			held, uncertain := x.uncertain[id]
			require.That(t, tracked != test.known && uncertain != test.known && x.editor.Value() == "manual" && (test.known || held.draft == "manual"), tracked, x.editor.Value())
			if test.known {
				retry := send()
				require.That(t, retry != id, "reused operation")
			} else {
				drain(t, m, m.queryOperations(x, true))
				var ref proto.OperationRef
				viewRequest(t, d, proto.MethodOperationsGet, &ref)
				require.That(t, ref.OperationID == id, ref)
			}
		})
	}
	m, d, x := routedFixture(t)
	x.draftRoute = "A"
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	d.on(proto.MethodSessionNew, fixedReply(nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "cleanup_pending"}))
	x.editor.SetValue("new")
	for range 2 {
		drain(t, m, m.send())
		viewRequest(t, d, proto.MethodSessionNew, nil)
		require.That(t, x.draftOnly() && x.editor.Value() == "new", "creation refusal retained")
	}
}

func TestDisconnectedSubmitRestoresEditorOnce(t *testing.T) {
	m, d := modelFixture(t)
	x := m.cur
	x.logicalID, x.session, x.ready = "L", "h", true
	x.nextRouteID, x.snapshot.Meta.Source = "A", "cx"
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	x.editor.SetValue("original")
	cmd := m.send()
	require.That(t, cmd != nil, "submit rejected")
	cmd()
	p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
	x.editor.SetValue("new typing")
	m.dropConnection()
	require.That(t, !m.canReviewReceipts(x), m.toast)
	require.That(t, x.editor.Value() == "original" && x.uncertain[p.OperationID].draft == "original" && x.operations[p.OperationID].OperationID == p.OperationID, "input or query identity lost")
	mustContain(t, m, "送达情况未知", "草稿已恢复")
	x.setDraft("new typing")
	m.operationUpdate(x, proto.OperationStatus{LogicalID: "L", OperationID: p.OperationID, State: "unknown"})
	require.That(t, x.editor.Value() == "new typing" && len(x.uncertain) == 1, "duplicate unknown result overwrote edits")
	noRequest(t, d)
}

func TestPendingExitRequiresConsent(t *testing.T) {
	m, d := modelFixture(t)
	x := m.cur
	x.logicalID = "L"
	x.session = "h"
	o := proto.OperationStatus{LogicalID: "L", OperationID: "q", State: "registered"}
	x.operations = map[string]proto.OperationStatus{"q": o}
	x.unsent = map[string]echo{"q": {draft: "original [image1]", images: []view.Image{{Data: "abc"}}}}
	press(t, m, key('d', tea.ModCtrl))
	mustContain(t, m, "待决输入")
	press(t, m, key('n'))
	noQueuedRequest(t, d)

	o.State = "unknown"
	drain(t, m, event(m, proto.EventSessionOperationChanged, o))
	x.setDraft("")
	require.That(t, !x.pendingInput(), "a retained copy must not block another send")
	drain(t, m, m.requestRemoval(x))
	mustContain(t, m, "待决输入")
	press(t, m, key('n'))
	press(t, m, key('d', tea.ModCtrl))
	mustContain(t, m, "待决输入")
	press(t, m, key('n'))

	o.State, o.NotDelivered = "interrupted_unsent", true
	drain(t, m, event(m, proto.EventSessionOperationChanged, o))
	require.That(t, x.editor.Value() == "original [image1]" && len(x.images) == 1, "rejection lost the original body")
}

func TestRouteDefaultsLabelsAndAvailability(t *testing.T) {
	m, d := modelFixture(t)
	x := m.cur
	rows := routeRowsFixture()
	rows[1].BackendID = rows[0].BackendID
	rows[0].Provider = "provider\x1b[31mA"
	rows[1].Provider = "providerB"
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: rows, Current: routeModel(rows[1])}
	m.lastRoute = map[string]string{m.daemonKey(): "B"}
	r, _ := m.nextRoute(x)
	require.That(t, r.RouteID == "B", r)
	m.lastRoute[m.daemonKey()] = "invalid"
	r, _ = m.nextRoute(x)
	require.That(t, r.RouteID == "A", "model hint overrode catalog order")
	rows[0].Available = false
	r, _ = m.nextRoute(x)
	require.That(t, r.RouteID == "B", "did not skip unavailable route")
	rows[1].Available = false
	r, _ = m.nextRoute(x)
	require.That(t, r.RouteID == "", "suggested an unavailable route")
	rows[0].Available = true
	opts, _, _ := m.routeOptions(x)
	require.That(t, opts[0].label != opts[1].label && !strings.Contains(opts[0].label, "\x1b") && strings.Contains(m.routeLabel(x, "B"), "providerB"), opts)
	x.draftRoute = "B"
	x.editor.SetValue("unsent")
	drain(t, m, m.send())
	noQueuedRequest(t, d)
	require.That(t, x.editor.Value() == "unsent" && x.draftRoute == "B", "unavailable route lost the draft or changed selection")
	s := &x.snapshot.Meta
	s.Busy = true
	s.ActiveRoute, s.Source = "B", rows[1].BackendID
	require.That(t, !m.turnSettings(x).active, "draft reused stale active settings")
	s.SwitchState = "dispatching"
	require.That(t, strings.Contains(strings.Join(m.extraLines(x, 80), ""), "派发中"), "missing switch state")
}

func TestApprovalKeyboardKeepsDraftAndImage(t *testing.T) {
	m, d := modelFixture(t)
	x := focusLive(t, m, d, "a")
	x.editor.SetValue("keep [image1]")
	x.images = []view.Image{{Data: "abc"}}
	withDialogs(t, m, "a", proto.Dialog{ID: "approve", Method: "confirm", Title: "Approve?"})
	require.That(t, strings.Contains(m.askHint(x), "F6"), "missing shortcut")
	press(t, m, key(tea.KeyF6))
	require.That(t, x.askFocus, "no focus")
	press(t, m, key(tea.KeyF6))
	require.That(t, !x.askFocus && x.editor.Value() == "keep [image1]" && len(x.images) == 1, "draft disturbed")
	noQueuedRequest(t, d)
}
