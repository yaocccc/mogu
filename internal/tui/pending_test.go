package tui

import (
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPendingRecoverOfflineByClick(t *testing.T) {
	m, d := modelFixture(t)
	x := m.cur
	m.dropConnection()
	m.holdInput(x, "a", echo{draft: "first"})
	m.holdInput(x, "b", echo{draft: "second [image1]", images: []view.Image{imgA}})
	_ = m.View()
	hit := m.lay.pending
	require.That(t, hit.w > 0, "missing offline action")
	drain(t, m, pressAt(m, m.lay.mainX+hit.x, hit.y))
	p := m.top()
	require.That(t, p != nil && len(p.options) == 2 && p.options[1].detail == "b", "missing held input")
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	require.That(t, x.editor.Value() == "second [image1]" && slices.Equal(x.images, []view.Image{imgA}) && len(x.uncertain) == 1 && x.uncertain["a"].draft == "first", "wrong draft or attachments")
	noRequest(t, d)
}

func TestPendingCreationWithoutSession(t *testing.T) {
	m, d := modelFixture(t)
	m.routes = true
	x := m.cur
	x.creationID, x.creationState = "creation", "create_unknown"
	d.on(proto.MethodOperationsAcknowledge, func(proto.Frame) (any, *proto.Error) {
		return proto.OperationStatus{OperationID: "creation", State: "acknowledged"}, nil
	})
	choosePending(t, m, "acknowledge")
	require.That(t, m.top() != nil && m.top().kind == kindConfirm, "missing creation confirmation")
	noRequest(t, d)
	press(t, m, key('y'))
	var ref proto.OperationRef
	expect(t, d, proto.MethodOperationsAcknowledge, &ref)
	require.That(t, ref.OperationID == "creation" && x.creationID == "", "creation did not settle")
	noRequest(t, d)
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
	require.That(t, ref.OperationID == "op" && m.pendingAction(x) == "", "acknowledgement did not settle")
	noRequest(t, d)
}
