package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

func TestResumeDeleteConfirmationAndFrame(t *testing.T) {
	for _, tc := range []struct {
		name, file, method, confirm string
		native, logical, hideOnly   bool
	}{
		{"file wins", "/project/session.jsonl", proto.MethodSessionsDelete, "永久删除", true, true, false},
		{"native", "", proto.MethodSessionsDelete, "永久删除", true, true, false},
		{"hide only reply", "", proto.MethodSessionsDelete, "永久删除", true, true, true},
		{"logical", "", proto.MethodSessionsHide, "保留原生历史", false, true, false},
		{"old daemon", "", "", "", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d := modelFixture(t)
			m.logical = tc.logical
			row := proto.SessionSummary{LogicalID: "id", File: tc.file, Name: "sample", NativeDelete: tc.native}
			d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
				return proto.SessionsListResult{Sessions: []proto.SessionSummary{row}}, nil
			})
			if tc.hideOnly {
				d.on(proto.MethodSessionsDelete, func(proto.Frame) (any, *proto.Error) {
					return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "hide_only"}
				})
			}
			drain(t, m, m.openResume(false))
			expect(t, d, proto.MethodSessionsList, nil)
			p := m.top()
			press(t, m, key('d', tea.ModCtrl))
			noRequest(t, d)
			if tc.method == "" {
				if m.top() != p {
					t.Fatal("unexpected confirmation")
				}
				return
			}
			mustContain(t, m, tc.confirm)
			press(t, m, key('y'))
			var ref proto.SessionsDeleteParams
			expect(t, d, tc.method, &ref)
			if ref.File != tc.file || (tc.file == "" && ref.LogicalID != row.LogicalID) || (tc.file != "" && ref.LogicalID != "") || ref.Force {
				t.Fatal(ref)
			}
			if tc.hideOnly {
				if m.top() != p || !strings.Contains(m.toast.text, "只能隐藏") {
					t.Fatal(m.toast)
				}
				noRequest(t, d)
			}
		})
	}
}

func TestLogicalLiveHideRefreshAndRestore(t *testing.T) {
	m, d := modelFixture(t)
	m.logical = true
	m.openedLive = true
	row := proto.SessionInfo{Session: "live", LogicalID: "hidden-id", Cwd: m.opts.Cwd}
	x := m.cur
	x.session, x.logicalID, x.ready = row.Session, row.LogicalID, true
	m.acceptLive([]proto.SessionInfo{row})
	if len(m.sideEntries()) != 1 {
		t.Fatal("missing ordinary live row")
	}
	row.Hidden = true
	m.acceptLive([]proto.SessionInfo{row})
	if len(m.sideEntries()) != 0 {
		t.Fatal("live hidden flag ignored")
	}
	row.Hidden = false
	m.acceptLive([]proto.SessionInfo{row})
	m.recent = nil
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		var p proto.SessionsListParams
		json.Unmarshal(f.Params, &p)
		result := proto.SessionsListResult{}
		if p.Hidden {
			result.Sessions = []proto.SessionSummary{{LogicalID: row.LogicalID, Cwd: row.Cwd, Name: "same title"}}
		}
		return result, nil
	})
	drain(t, m, m.openResume(false))
	p := m.top()
	old := p.version
	m.askDelete(target{session: row.Session, logicalID: row.LogicalID})
	mustContain(t, m, "/resume", "已隐藏")
	press(t, m, key('y'))
	if p.version == old || m.top() != p || !strings.Contains(m.toast.text, "已隐藏，原生历史保留") || m.byID(x.id) != nil {
		t.Fatalf("hide result: %v %v", m.top(), m.toast)
	}
	if len(m.sideEntries()) != 0 || !m.hidden[row.LogicalID] {
		t.Fatal("missing hide overlay while awaiting live refresh")
	}
	hidden := row
	hidden.Hidden = true
	m.acceptLive([]proto.SessionInfo{hidden})
	if len(m.sideEntries()) != 0 || m.hidden[row.LogicalID] {
		t.Fatal("authoritative hidden row did not replace the overlay")
	}
	press(t, m, key(tea.KeyTab), key(tea.KeyTab))
	if !p.hidden || !strings.Contains(p.subtitle, "已隐藏") {
		t.Fatal(p.subtitle)
	}
	d.on(proto.MethodSessionOpen, func(proto.Frame) (any, *proto.Error) { return proto.SessionOpened{Session: row}, nil })
	press(t, m, key(tea.KeyEnter))
	var ref proto.LogicalRef
	expect(t, d, proto.MethodSessionsRestore, &ref)
	if ref.LogicalID != row.LogicalID {
		t.Fatal(ref)
	}
	expect(t, d, proto.MethodSessionOpen, &ref)
	if ref.LogicalID != row.LogicalID || len(m.sideEntries()) != 1 || m.cur.logicalID != row.LogicalID {
		t.Fatal("restore/open mismatch")
	}
}

func TestResumeCursorAndListChanged(t *testing.T) {
	m, d := modelFixture(t)
	m.logical = true
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		var p proto.SessionsListParams
		json.Unmarshal(f.Params, &p)
		if p.Cursor != "" {
			return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "list_changed"}
		}
		return proto.SessionsListResult{Next: "more", Sessions: []proto.SessionSummary{{LogicalID: "first"}}}, nil
	})
	drain(t, m, m.openResume(false))
	p := m.top()
	old := p.version
	press(t, m, key('l', tea.ModCtrl))
	if p.version == old || p.nextPage != "more" || len(p.options) != 1 {
		t.Fatal("did not restart list")
	}
	d.on(proto.MethodSessionsList, func(f proto.Frame) (any, *proto.Error) {
		var q proto.SessionsListParams
		json.Unmarshal(f.Params, &q)
		if q.Cursor != "more" || q.Cwd != "/project" {
			return nil, &proto.Error{Code: proto.CodeBadRequest}
		}
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{{LogicalID: "page2"}}}, nil
	})
	press(t, m, key('l', tea.ModCtrl))
	if len(p.options) != 2 || p.options[1].data.(proto.SessionSummary).LogicalID != "page2" {
		t.Fatal(p.options)
	}
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	var ref proto.LogicalRef
	expect(t, d, proto.MethodSessionOpen, &ref)
	if ref.LogicalID != "page2" {
		t.Fatal(ref)
	}
	m.logical = false
	drain(t, m, m.openResume(false))
	press(t, m, key(tea.KeyTab), key(tea.KeyTab))
	p = m.top()
	if p.scopeAll || p.hidden || strings.Contains(p.subtitle, "已隐藏") {
		t.Fatal("legacy hidden filter")
	}
}

func TestRoutedFirstSubscribeFailure(t *testing.T) {
	m, d := modelFixture(t)
	m.logical, m.routes = true, true
	x := m.cur
	x.draftRoute = "A"
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	info := proto.SessionInfo{Session: "h", LogicalID: "L", SelectedRoute: "A", SelectionVersion: 4}
	d.on(proto.MethodSessionNew, func(proto.Frame) (any, *proto.Error) { return proto.SessionOpened{Session: info}, nil })
	d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) { return nil, &proto.Error{Code: proto.CodeUnavailable} })
	x.editor.SetValue("first [image1]")
	x.images = []view.Image{{MimeType: "image/png", Data: "AQID"}}
	drain(t, m, m.send(false))
	if x.editor.Value() != "first [image1]" || len(x.images) != 1 || len(x.operations) != 0 || len(x.unsent) != 0 {
		t.Fatal("phantom submit or lost draft")
	}
	d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) {
		return proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: info}}, nil
	})
	drain(t, m, m.subscribe(x))
	for len(d.requests) > 0 {
		if req(t, d).Method == proto.MethodSessionSubmit {
			t.Fatal("automatically submitted")
		}
	}
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	d.on(proto.MethodSessionSubmit, func(f proto.Frame) (any, *proto.Error) {
		var p proto.SubmitParams
		json.Unmarshal(f.Params, &p)
		return proto.OperationStatus{LogicalID: info.LogicalID, OperationID: p.OperationID, State: "accepted"}, nil
	})
	drain(t, m, m.send(false))
	var p proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &p)
	if p.Text != "first [image1]" || len(p.Images) != 1 || p.OperationID == "" || x.operations[p.OperationID].State != "accepted" || len(x.unsent) != 0 {
		t.Fatal(p)
	}
}

func TestFirstSubscribeRejectsChangedSelection(t *testing.T) {
	m, d := modelFixture(t)
	m.logical, m.routes = true, true
	x := m.cur
	x.draftRoute = "A"
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	info := proto.SessionInfo{Session: "h", LogicalID: "L", SelectedRoute: "A", SelectionVersion: 2}
	d.on(proto.MethodSessionNew, func(proto.Frame) (any, *proto.Error) { return proto.SessionOpened{Session: info}, nil })
	d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) {
		s := info
		s.SelectionVersion++
		return proto.Snapshot{Meta: proto.SessionMeta{SessionInfo: s}}, nil
	})
	x.editor.SetValue("confirm route")
	drain(t, m, m.send(false))
	if x.editor.Value() != "confirm route" || len(x.operations) != 0 || x.sending {
		t.Fatal("submitted against changed selection")
	}
	for len(d.requests) > 0 {
		if req(t, d).Method == proto.MethodSessionSubmit {
			t.Fatal("sent despite conflict")
		}
	}
}

func TestHideWithPendingInputKeepsBothTabs(t *testing.T) {
	m, d := modelFixture(t)
	m.logical = true
	x := m.cur
	x.session, x.logicalID = "h", "L"
	x.unsent = map[string]echo{"queued": {draft: "input"}}
	other := m.addTab(x.cwd)
	other.explicit = true
	drain(t, m, m.activate(other))
	m.askDelete(target{logicalID: x.logicalID})
	press(t, m, key('y'))
	mustContain(t, m, "待决输入")
	press(t, m, key('n'))
	if m.cur != other || m.byID(x.id) != x || x.unsent["queued"].draft != "input" || !m.hidden[x.logicalID] {
		t.Fatal("closed or lost another tab")
	}
	m.dropConnection()
	if m.hidden[x.logicalID] {
		t.Fatal("visibility survived new connection")
	}
	for len(d.requests) > 0 {
		if req(t, d).Method == proto.MethodSessionUnsubscribe {
			t.Fatal("unexpected close")
		}
	}
}

func TestUnsequencedAcknowledgementSupersedesPendingSnapshot(t *testing.T) {
	m, d := modelFixture(t)
	m.routes = true
	x := m.cur
	x.logicalID = "L"
	o := proto.OperationStatus{LogicalID: "L", OperationID: "op", State: "accepted", Reason: "terminal_unknown"}
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{o}
	o.State = "acknowledged"
	drain(t, m, event(m, proto.EventSessionOperationChanged, o))
	drain(t, m, m.routeCommand(x, "ack-operation", "op"))
	drain(t, m, m.queryOperations(x, true))
	if m.top() != nil || strings.Contains(strings.Join(m.extraLines(x, 80), ""), "结果未知") {
		t.Fatal("acknowledged still unresolved")
	}
	noRequest(t, d)
}

func TestRoutedReceiptOrderingAndSendGate(t *testing.T) {
	m, d := modelFixture(t)
	m.routes = true
	x := m.cur
	x.session, x.logicalID, x.ready = "h", "L", true
	x.snapshot.Meta.SelectedRoute = "A"
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	o := proto.OperationStatus{OperationID: "op", LogicalID: "L", State: "accepted", Reason: "terminal_unknown", Seq: 1}
	x.operations = map[string]proto.OperationStatus{"op": o}
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{o}
	ack := o
	ack.State, ack.Seq = "acknowledged", 3
	drain(t, m, event(m, proto.EventSessionOperationChanged, ack))
	drain(t, m, event(m, proto.EventSessionOperationChanged, o))
	m.routeCommand(x, "ack-operation", "op")
	if m.top() != nil || operationOutstanding(ack) || x.orderedStatus(o).State != "acknowledged" || len(x.operations) != 0 {
		t.Fatal("stale or acknowledgeable state")
	}
	x.editor.SetValue("manual")
	drain(t, m, m.send(false))
	expect(t, d, proto.MethodSessionSubmit, nil)
	ack.State, ack.Reason, ack.Seq = "failed", "interrupted", 4
	drain(t, m, event(m, proto.EventSessionOperationChanged, ack))
	if !strings.Contains(m.toast.text, "轮次被中断（输入已送达，未重发）") {
		t.Fatal(m.toast)
	}
}

func TestRoutedPredispatchRefusalAndUncertainty(t *testing.T) {
	for _, test := range []struct {
		code, reason string
		known        bool
	}{{proto.CodeUnavailable, "reconciliation_required", false}, {proto.CodeUnavailable, "binding_closing", true}, {proto.CodeUnavailable, "identity_pending", true}, {proto.CodeUnavailable, "binding_changed", true}, {proto.CodeUnavailable, "history_unavailable", true}, {proto.CodeNotFound, "", true}, {proto.CodeUnknown, "", false}} {
		t.Run(test.code+test.reason, func(t *testing.T) {
			m, d := modelFixture(t)
			m.routes, m.logical = true, true
			x := m.cur
			x.session, x.logicalID, x.ready = "h", "L", true
			x.snapshot.Meta.SessionInfo = proto.SessionInfo{Session: "h", LogicalID: "L", SelectedRoute: "A"}
			m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
			d.on(proto.MethodSessionSubmit, func(proto.Frame) (any, *proto.Error) { return nil, &proto.Error{Code: test.code, Reason: test.reason} })
			info := x.meta()
			d.on(proto.MethodSessionOpen, func(proto.Frame) (any, *proto.Error) { return proto.SessionOpened{Session: info.SessionInfo}, nil })
			d.on(proto.MethodSessionSubscribe, func(proto.Frame) (any, *proto.Error) { return proto.Snapshot{Meta: info}, nil })
			x.editor.SetValue("manual")
			drain(t, m, m.send(false))
			var p proto.SubmitParams
			expect(t, d, proto.MethodSessionSubmit, &p)
			_, tracked := x.operations[p.OperationID]
			held, uncertain := x.uncertain[p.OperationID]
			if tracked == test.known || uncertain == test.known || test.known && x.editor.Value() != "manual" || !test.known && (x.editor.Value() != "" || held.draft != "manual") {
				t.Fatal(tracked, x.editor.Value())
			}
			if test.known {
				drain(t, m, m.send(false))
				var retry proto.SubmitParams
				expect(t, d, proto.MethodSessionSubmit, &retry)
				if retry.OperationID == p.OperationID {
					t.Fatal("reused operation")
				}
			} else {
				drain(t, m, m.queryOperations(x, true))
				var ref proto.OperationRef
				expect(t, d, proto.MethodOperationsGet, &ref)
				if ref.OperationID != p.OperationID {
					t.Fatal(ref)
				}
				noRequest(t, d)
			}
		})
	}
	m, d := modelFixture(t)
	m.routes = true
	x := m.cur
	x.draftRoute = "A"
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	d.on(proto.MethodSessionNew, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "cleanup_pending"}
	})
	x.editor.SetValue("new")
	drain(t, m, m.send(false))
	if x.creationID != "" || x.editor.Value() != "new" {
		t.Fatal("creation refusal retained")
	}
	drain(t, m, m.send(false))
	expect(t, d, proto.MethodSessionNew, nil)
	expect(t, d, proto.MethodSessionNew, nil)
}

func TestDisconnectedSubmitIsHeldOutsideEditor(t *testing.T) {
	m, d := modelFixture(t)
	m.routes = true
	x := m.cur
	x.logicalID, x.session, x.ready = "L", "h", true
	x.snapshot.Meta.SelectedRoute = "A"
	m.previews[x.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	x.editor.SetValue("original")
	cmd := m.send(false)
	if cmd == nil {
		t.Fatal("submit rejected")
	}
	cmd()
	var p proto.SubmitParams
	expect(t, d, proto.MethodSessionSubmit, &p)
	x.editor.SetValue("new typing")
	m.dropConnection()
	if x.editor.Value() != "new typing" || x.uncertain[p.OperationID].draft != "original" || x.operations[p.OperationID].OperationID != p.OperationID {
		t.Fatal("input or query identity lost")
	}
	m.operationUpdate(x, proto.OperationStatus{LogicalID: "L", OperationID: p.OperationID, State: "unknown"})
	if x.editor.Value() != "new typing" || len(x.uncertain) != 1 {
		t.Fatal("restored twice")
	}
	noRequest(t, d)
}

func TestQueuedCloseRequiresConsent(t *testing.T) {
	m, d := modelFixture(t)
	x := m.cur
	x.logicalID = "L"
	x.session = "h"
	o := proto.OperationStatus{LogicalID: "L", OperationID: "q", State: "queued"}
	x.operations = map[string]proto.OperationStatus{"q": o}
	x.unsent = map[string]echo{"q": {draft: "queued [image1]", images: []view.Image{{Data: "abc"}}}}
	drain(t, m, m.requestClose(x))
	mustContain(t, m, "待决输入")
	press(t, m, key('n'))
	noRequest(t, d)
	o.State = "interrupted_unsent"
	drain(t, m, event(m, proto.EventSessionOperationChanged, o))
	if x.editor.Value() != "queued [image1]" || len(x.images) != 1 {
		t.Fatal("queue lost")
	}
}

func TestRouteDefaultsLabelsIntentsAndDowngrade(t *testing.T) {
	m, d := modelFixture(t)
	x := m.cur
	rows := routeRowsFixture()
	rows[1].BackendID = rows[0].BackendID
	rows[0].Provider = "provider\x1b[31mA"
	rows[1].Provider = "providerB"
	pv := &proto.ModelsPreviewResult{DefaultRoute: "B", Routes: rows}
	m.previews[x.cwd] = pv
	r, _ := m.selectedRoute(x)
	if r.RouteID != "B" {
		t.Fatal(r)
	}
	pv.DefaultRoute = "invalid"
	if r, _ := m.selectedRoute(x); r.RouteID != "" {
		t.Fatal("guessed ambiguous default")
	}
	pv.Current = routeModel(rows[0])
	if r, _ := m.selectedRoute(x); r.RouteID != "" {
		t.Fatal("legacy Pi hint replaced an invalid routed default")
	}
	opts, _, _ := m.routeOptions(x)
	if opts[0].label == opts[1].label || strings.Contains(opts[0].label, "\x1b") || !strings.Contains(m.routeLabel(x, "B"), "providerB") {
		t.Fatal(opts)
	}
	x.draftRoute = "B"
	x.editor.SetValue("legacy")
	drain(t, m, m.send(false))
	noRequest(t, d)
	if x.editor.Value() != "legacy" {
		t.Fatal("lost routed legacy draft")
	}
	s := &x.snapshot.Meta
	s.Busy = true
	s.ActiveRoute, s.Source = "B", r.BackendID
	if routedIntent(x, false) != "next" {
		t.Fatal("inferred fileless capability")
	}
	s.Intents = []string{"steer", "next"}
	if routedIntent(x, false) != "steer" || routedIntent(x, true) != "next" {
		t.Fatal("ignored intents")
	}
	s.Intents = []string{"followUp"}
	if routedIntent(x, true) != "followUp" {
		t.Fatal("ignored followUp")
	}
	s.SwitchState = "transferring"
	if !strings.Contains(strings.Join(m.extraLines(x, 80), ""), "移交中") {
		t.Fatal("missing switch state")
	}
}

func TestApprovalKeyboardKeepsDraftAndImage(t *testing.T) {
	m, d := modelFixture(t)
	x := focusLive(t, m, d, "a")
	x.editor.SetValue("keep [image1]")
	x.images = []view.Image{{Data: "abc"}}
	withDialogs(t, m, "a", proto.Dialog{ID: "approve", Method: "confirm", Title: "Approve?"})
	if !strings.Contains(m.askHint(x), "F6") {
		t.Fatal("missing shortcut")
	}
	press(t, m, key(tea.KeyF6))
	if !x.askFocus {
		t.Fatal("no focus")
	}
	press(t, m, key(tea.KeyF6))
	if x.askFocus || x.editor.Value() != "keep [image1]" || len(x.images) != 1 {
		t.Fatal("draft disturbed")
	}
	noRequest(t, d)
}

func TestResumeDeleteReferencedCodex(t *testing.T) {
	m, d := modelFixture(t)
	m.logical = true
	row := proto.SessionSummary{LogicalID: "id", Name: "sample", DeleteAll: "members"}
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{row}}, nil
	})
	d.on(proto.MethodSessionsDelete, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "delete_referenced"}
	})
	drain(t, m, m.openResume(false))
	expect(t, d, proto.MethodSessionsList, nil)
	press(t, m, key('d', tea.ModCtrl))
	press(t, m, key('y'))
	var del proto.SessionsDeleteParams
	expect(t, d, proto.MethodSessionsDelete, &del)
	if del.LogicalID != row.LogicalID || del.DeleteAll != row.DeleteAll || del.Force || del.File != "" {
		t.Fatal(del)
	}
	mustContain(t, m, "分支", "仅隐藏")
	press(t, m, key('n'))
	noRequest(t, d)
}

func TestResumeDeleteAllRequiresConfirmation(t *testing.T) {
	m, d := modelFixture(t)
	m.logical = true
	row := proto.SessionSummary{LogicalID: "id", Name: "sample", DeleteAll: "confirmed-set"}
	d.on(proto.MethodSessionsList, func(proto.Frame) (any, *proto.Error) {
		return proto.SessionsListResult{Sessions: []proto.SessionSummary{row}}, nil
	})
	d.on(proto.MethodSessionsDelete, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "hide_only"}
	})
	drain(t, m, m.openResume(false))
	expect(t, d, proto.MethodSessionsList, nil)
	press(t, m, key('d', tea.ModCtrl))
	noRequest(t, d)
	mustContain(t, m, "全部原生会话", "子线程")
	press(t, m, key('y'))
	var del proto.SessionsDeleteParams
	expect(t, d, proto.MethodSessionsDelete, &del)
	if del.DeleteAll != row.DeleteAll || del.LogicalID != row.LogicalID || del.Force || del.File != "" {
		t.Fatal(del)
	}
	mustContain(t, m, "仅隐藏")
	noRequest(t, d)
	press(t, m, key('y'))
	expect(t, d, proto.MethodSessionsHide, nil)
}
