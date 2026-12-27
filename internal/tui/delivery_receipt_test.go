package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDirectReceiptsDoNotRenderExtraMessages(t *testing.T) {
	m, d, x := boundWithModels(t)
	x.snapshot.Meta.Busy = true
	d.on(proto.MethodSessionSubmit, replyToSubmit("send_attempting", "", false))
	x.setDraft("private pending message")
	press(t, m, key(tea.KeyEnter))
	p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
	op := x.operations[p.OperationID]
	for _, state := range []string{"send_attempting", "accepted", "completed"} {
		op.State = state
		op.Seq++
		x.snapshot.Meta.PendingOperations = []proto.OperationStatus{op}
		drain(t, m, m.reconcileOperations(x))
		require.That(t, !m.canReviewReceipts(x), state)
		if state == "completed" {
			require.That(t, len(x.echoes) == 0, state)
			mustNotContain(t, m, "private pending")
		} else {
			require.That(t, len(x.items()) == 1 && x.items()[0].Text == "private pending message", state)
			mustContain(t, m, "private pending")
		}
		if state == "send_attempting" {
			mustContain(t, m, "正在发送…")
		} else {
			mustNotContain(t, m, "正在发送…")
		}
		for _, w := range []int{32, 90} {
			m.update(tea.WindowSizeMsg{Width: w, Height: 16})
			mustNotContain(t, m, "排队中", "继续未发送", "alt+up")
		}
	}
	noQueuedRequest(t, d)
}

func TestUnknownFirstObservedByReceiptLookup(t *testing.T) {
	for _, state := range []string{"unknown", "acknowledged"} {
		t.Run(state, func(t *testing.T) {
			m, d, x := boundWithModels(t)
			d.on(proto.MethodSessionSubmit, replyToSubmit("send_attempting", "", false))
			x.setDraft("first")
			press(t, m, key(tea.KeyEnter))
			p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
			op := proto.OperationStatus{LogicalID: "L", OperationID: p.OperationID, State: state, Seq: 7}
			d.on(proto.MethodOperationsGet, fixedReply(op, nil))
			drain(t, m, m.reconcileOperations(x))
			ref := nextParams[proto.OperationRef](t, d, proto.MethodOperationsGet)
			require.That(t, ref.OperationID == p.OperationID && m.toast.level == levelWarning, ref, m.toast)
			require.That(t, x.editor.Value() == "first", "lookup did not restore input")
			x.setDraft("edited")
			m.toast = toast{}
			drain(t, m, event(m, proto.EventSessionOperationChanged, op))
			require.That(t, m.toast.text == "" && x.editor.Value() == "edited", m.toast)
			noQueuedRequest(t, d)
		})
	}
}

func TestTurnOutcomeAfterPendingMembershipEnds(t *testing.T) {
	m, d, x := boundWithModels(t)
	d.on(proto.MethodSessionSubmit, replyToSubmit("send_attempting", "", false))
	x.setDraft("sent")
	press(t, m, key(tea.KeyEnter))
	p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
	op := proto.OperationStatus{LogicalID: "L", OperationID: p.OperationID, State: "accepted", Seq: 1}
	drain(t, m, event(m, proto.EventSessionOperationChanged, op))
	drain(t, m, m.reconcileOperations(x))
	require.That(t, m.toast.text == "" && !x.pendingInput(), m.toast)
	op.Reason, op.Seq = "terminal_unknown", 2
	drain(t, m, event(m, proto.EventSessionOperationChanged, op))
	mustContain(t, m, "轮次结果未知")
	m.toast = toast{}
	op.State, op.Seq = "acknowledged", 3
	drain(t, m, event(m, proto.EventSessionOperationChanged, op))
	require.That(t, m.toast.text == "" && x.editor.Value() == "", m.toast)
	noQueuedRequest(t, d)
}

func TestInspectMissingThenUnknownRestoresInput(t *testing.T) {
	m, d, x := boundWithModels(t)
	d.on(proto.MethodSessionSubmit, replyToSubmit("send_attempting", "", false))
	x.setDraft("first")
	press(t, m, key(tea.KeyEnter))
	p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
	d.on(proto.MethodOperationsGet, fixedReply(nil, &proto.Error{Code: proto.CodeNotFound}))
	drain(t, m, m.reconcileOperations(x))
	nextParams[proto.OperationRef](t, d, proto.MethodOperationsGet)
	require.That(t, x.editor.Value() == "" && m.toast.text == "", m.toast)
	op := proto.OperationStatus{LogicalID: "L", OperationID: p.OperationID, State: "unknown", Seq: 2}
	d.on(proto.MethodOperationsGet, fixedReply(op, nil))
	press(t, m, key('r', tea.ModAlt))
	ref := nextParams[proto.OperationRef](t, d, proto.MethodOperationsGet)
	require.That(t, ref.OperationID == p.OperationID && x.editor.Value() == "first", ref, x.editor.Value())
	mustContain(t, m, "送达情况未知", "草稿已恢复")
	noQueuedRequest(t, d)
}

func TestPastReceiptDoesNotObscureNewRun(t *testing.T) {
	m, _, x := boundFixture(t)
	x.snapshot.Meta.SwitchState = "unknown"
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{
		{LogicalID: "L", OperationID: "old", State: "accepted", Reason: "terminal_unknown"},
		{LogicalID: "L", OperationID: "current", State: "accepted"},
	}
	mustNotContain(t, m, "路由切换：未知", "Route switch: unknown")
	require.That(t, x.runningOperation() == "current", "past receipt obscured the active run")
}

func TestPendingReceiptReadOnly(t *testing.T) {
	m, d, x := boundFixture(t)
	op := proto.OperationStatus{LogicalID: "L", OperationID: "op", State: "unknown", Seq: 1}
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{op}
	d.on(proto.MethodOperationsGet, func(proto.Frame) (any, *proto.Error) { return op, nil })
	press(t, m, key('r', tea.ModAlt))
	require.That(t, m.top() == nil, "receipt query opened an action menu")
	var ref proto.OperationRef
	expect(t, d, proto.MethodOperationsGet, &ref)
	require.That(t, ref.OperationID == "op" && m.top() == nil, "not a pure query")
	noRequest(t, d)
	m.toast = toast{}
	op.State, op.Seq = "acknowledged", 2
	drain(t, m, event(m, proto.EventSessionOperationChanged, op))
	require.That(t, m.toast.text == "", "remote settlement repeated the manual lookup", m.toast)
	require.That(t, !m.canReviewReceipts(x), "automatic settlement did not end waiting")
	noRequest(t, d)
}
