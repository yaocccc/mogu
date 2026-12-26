package tui

import (
	"encoding/json"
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

func TestCreationReceiptTabSwitch(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"before lookup", "during lookup"} {
		t.Run(when, func(t *testing.T) {
			switchBeforeLookup := when == "before lookup"
			m, d := modelFixture(t)
			a := m.cur
			a.draftRoute = "A"
			m.previews[a.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
			d.on(proto.MethodSessionNew, func(proto.Frame) (any, *proto.Error) {
				return nil, &proto.Error{Code: proto.CodeUnavailable, Reason: "creation_unconfirmed"}
			})
			d.on(proto.MethodOperationsGet, func(f proto.Frame) (any, *proto.Error) {
				var ref proto.OperationRef
				_ = json.Unmarshal(f.Params, &ref)
				return proto.OperationStatus{OperationID: ref.OperationID, LogicalID: "L", State: "discarded_empty", Seq: 8}, nil
			})
			a.editor.SetValue("A [image1]")
			a.images = []view.Image{imgA}
			send := m.send(false)
			require.That(t, send != nil && send() == nil, "missing session.new")
			var p proto.SessionNewParams
			newReq := req(t, d)
			require.That(t, newReq.Method == proto.MethodSessionNew, newReq.Method)
			require.NoError(t, json.Unmarshal(newReq.Params, &p))
			switchTab := func() toast {
				drain(t, m, m.newDraft())
				require.That(t, m.cur != a && m.toast.text == "", "creation toast followed focus", m.toast)
				m.cur.editor.SetValue("B")
				m.notice("B notice")
				return m.toast
			}
			var before toast
			if switchBeforeLookup {
				before = switchTab()
			}
			var lookup tea.Cmd
			select {
			case msg := <-m.conn.Events():
				lookup = m.receive(msg)
			case <-time.After(2 * time.Second):
				t.Fatal("no session.new reply")
			}
			if switchBeforeLookup {
				require.That(t, m.toast == before, "lookup replaced B notice", m.toast)
			} else {
				require.That(t, strings.Contains(m.toast.text, "正在查询"), m.toast)
				before = switchTab()
			}
			b := m.cur
			drain(t, m, lookup)
			var ref proto.OperationRef
			getReq := req(t, d)
			require.That(t, getReq.Method == proto.MethodOperationsGet, getReq.Method)
			require.NoError(t, json.Unmarshal(getReq.Params, &ref))
			require.That(t, ref.OperationID == p.CreationID && p.CreationID != "" && a.creationID == "" && a.creationState == "discarded_empty", ref, a.creationState)
			require.That(t, m.cur == b && m.toast == before && b.editor.Value() == "B" && len(b.images) == 0, m.toast, b.editor.Value())
			drain(t, m, m.activate(a))
			require.That(t, a.editor.Value() == "A [image1]" && slices.Equal(a.images, []view.Image{imgA}) && m.pendingAction(a) == "", a.editor.Value(), a.images)
			require.That(t, strings.Contains(m.toast.text, "可重新发送") && m.toastActive(time.Now()), m.toast)
			drain(t, m, m.activate(b))
			require.That(t, m.toast.text == "", "retry hint leaked", m.toast)
			m.notice("ordinary notice")
			drain(t, m, m.activate(a))
			require.That(t, m.toast.text == "ordinary notice", "replayed old receipt", m.toast)
			noQueuedRequest(t, d)
		})
	}
}

func TestCreationReceiptPendingTab(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	a := m.cur
	a.creationID = "first"
	a.editor.SetValue("A")
	drain(t, m, m.newDraft())
	b := m.cur
	check := request{method: proto.MethodOperationsGet, tab: a.id, op: "first", action: actCreateCheck}
	ack := request{method: proto.MethodOperationsAcknowledge, tab: a.id, op: "first", action: actCreateCheck}
	for _, tc := range []struct {
		r           request
		state, want string
	}{
		{check, "", "查询失败"},
		{check, "create_unknown", "未确认"},
		{ack, "", "失败"},
		{ack, "acknowledged", "可能已创建"},
	} {
		m.warn("B warning")
		before := m.toast
		frame := proto.Frame{Result: raw(proto.OperationStatus{OperationID: "first", State: tc.state})}
		if tc.state == "" {
			frame = proto.Frame{Error: &proto.Error{Code: proto.CodeUnavailable, Message: "offline"}}
		}
		drain(t, m, m.receive(client.Message{Tag: tc.r, Frame: frame}))
		require.That(t, m.cur == b && m.toast == before, tc.state, m.toast)
		drain(t, m, m.activate(a))
		require.That(t, strings.Contains(m.toast.text, tc.want) && !strings.Contains(m.toast.text, "可重新发送"), tc.state, m.toast)
		if tc.state == "acknowledged" {
			require.That(t, a.creationID == "" && m.pendingAction(a) == "", a.creationID)
		} else {
			require.That(t, a.creationID == "first" && m.pendingAction(a) == pendingInspect, a.creationID)
			press(t, m, key(tea.KeyEnter))
			require.That(t, strings.Contains(m.toast.text, m.keyLabel("mogu.session.pending")), m.toast)
		}
		drain(t, m, m.activate(b))
		require.That(t, m.toast.text == "" && a.editor.Value() == "A", m.toast, a.editor.Value())
	}
	b.setDraft("newer")
	drain(t, m, m.newDraft())
	require.That(t, m.cur == b && b.editor.Value() == "newer" && a.editor.Value() == "A")
	noQueuedRequest(t, d)
}

func TestCreationReceiptShortcutReopensOnlyOwner(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	a := m.cur
	a.creationID = "first"
	a.editor.SetValue("keep me")
	d.on(proto.MethodOperationsGet, func(proto.Frame) (any, *proto.Error) {
		return proto.OperationStatus{OperationID: "first", State: "bound", LogicalID: "L", Seq: 8}, nil
	})
	d.on(proto.MethodSessionOpen, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable}
	})
	check := m.key(key('r', tea.ModAlt))
	drain(t, m, m.newDraft())
	b := m.cur
	m.notice("B notice")
	before := m.toast
	drain(t, m, check)
	var ref proto.OperationRef
	getReq, openReq := req(t, d), req(t, d)
	require.That(t, getReq.Method == proto.MethodOperationsGet && openReq.Method == proto.MethodSessionOpen, getReq.Method, openReq.Method)
	require.NoError(t, json.Unmarshal(getReq.Params, &ref))
	var open proto.SessionOpenParams
	require.NoError(t, json.Unmarshal(openReq.Params, &open))
	require.That(t, ref.OperationID == "first" && open.LogicalID == "L" && a.logicalID == "L" && a.creationID == "", ref, open)
	require.That(t, m.cur == b && b.logicalID == "" && m.toast == before, m.toast)
	drain(t, m, m.activate(a))
	require.That(t, a.editor.Value() == "keep me" && strings.Contains(m.toast.text, "重新打开失败") && !strings.Contains(m.toast.text, "可重新发送"), m.toast)
	noQueuedRequest(t, d)
}

func TestCreationReceiptStaleID(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	a := m.cur
	a.creationID, a.draftRoute = "old", "A"
	a.editor.SetValue("draft")
	m.previews[a.cwd] = &proto.ModelsPreviewResult{Routes: routeRowsFixture()}
	old := request{method: proto.MethodOperationsGet, tab: a.id, op: "old", action: actCreateCheck}
	drain(t, m, m.receive(client.Message{Tag: old, Frame: proto.Frame{Result: raw(proto.OperationStatus{OperationID: "old", State: "not_written"})}}))
	require.That(t, strings.Contains(m.toast.text, "可重新发送"), m.toast)
	// Start a manual retry, but hold its command while old replies arrive.
	send := m.send(false)
	id := a.creationID
	require.That(t, send != nil && id != "" && id != "old" && m.toast.text == "", id, m.toast)
	m.notice("current")
	for _, r := range []request{
		{method: proto.MethodSessionNew, tab: a.id, op: "old", action: actCreate},
		old,
		{method: proto.MethodOperationsAcknowledge, tab: a.id, op: "old", action: actCreateCheck},
	} {
		drain(t, m, m.receive(client.Message{Tag: r, Frame: proto.Frame{Error: &proto.Error{Code: proto.CodeUnavailable, Reason: "creation_unconfirmed"}}}))
		if r.method != proto.MethodSessionNew {
			drain(t, m, m.receive(client.Message{Tag: r, Frame: proto.Frame{Result: raw(proto.OperationStatus{OperationID: "old", State: "acknowledged"})}}))
		}
		require.That(t, m.toast.text == "current" && a.creationID == id && a.creationState == "" && a.creating && a.sending, r.method, m.toast, a.creationID)
	}
	noQueuedRequest(t, d)
}
