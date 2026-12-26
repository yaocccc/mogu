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

func TestPendingReceiptExplicitAcknowledgement(t *testing.T) {
	m, d, x := boundFixture(t)
	op := proto.OperationStatus{LogicalID: "L", OperationID: "op", State: "unknown", Seq: 1}
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{op}
	d.on(proto.MethodOperationsGet, func(proto.Frame) (any, *proto.Error) { return op, nil })
	choosePending(t, m, pendingInspect)
	var ref proto.OperationRef
	expect(t, d, proto.MethodOperationsGet, &ref)
	require.That(t, ref.OperationID == "op" && m.top() == nil, "not a pure query")
	choosePending(t, m, "acknowledge")
	require.That(t, m.top() != nil && m.top().kind == kindConfirm, "missing confirmation")
	press(t, m, key(tea.KeyEnter)) // Cancel by default.
	noRequest(t, d)
	choosePending(t, m, "acknowledge")
	x.snapshot.Meta.PendingOperations = nil // settled while the prompt was open
	press(t, m, key('y'))
	noRequest(t, d)
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{op}
	d.on(proto.MethodOperationsAcknowledge, func(proto.Frame) (any, *proto.Error) {
		return proto.OperationStatus{LogicalID: "L", OperationID: "op", State: "acknowledged", Seq: 2}, nil
	})
	choosePending(t, m, "acknowledge")
	press(t, m, key('y'))
	expect(t, d, proto.MethodOperationsAcknowledge, &ref)
	require.That(t, ref.OperationID == "op" && !m.canReviewReceipts(x), "acknowledgement did not settle")
	noRequest(t, d)
}
