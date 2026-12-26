package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDirectEnterAndRemovedBindings(t *testing.T) {
	m, d, x := boundWithModels(t)
	for _, name := range []string{"app.message.steer", "app.message.cancelPending"} {
		require.That(t, len(m.opts.Keys.Keys(name)) == 0, name)
	}
	for _, name := range []string{"operation", "resume-next", "recover-input", "ack-operation", "cancel-next"} {
		_, ok := findBuiltin(name)
		require.That(t, !ok, "obsolete command", name)
	}
	x.snapshot.Meta.Busy, x.snapshot.Meta.ActiveThinking = true, "high"
	x.editor.SetValue("first")
	press(t, m, key(tea.KeyEnter, tea.ModAlt), key(tea.KeyUp, tea.ModAlt))
	noQueuedRequest(t, d)
	require.That(t, x.editor.Value() == "first", x.editor.Value())
	press(t, m, key(tea.KeyEnter, tea.ModShift))
	typeText(t, m, "second")
	require.That(t, x.editor.Value() == "first\nsecond", x.editor.Value())
	d.on(proto.MethodSessionSubmit, replyToSubmit("completed", "", false))
	press(t, m, key(tea.KeyEnter))
	p := nextParams[proto.SubmitParams](t, d, proto.MethodSessionSubmit)
	require.That(t, p.RouteID == "A" && p.Thinking == "high" && p.OperationID != "" && p.Text == "first\nsecond" && x.editor.Value() == "", p)
	x.setDraft("/help")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.top() != nil && !strings.Contains(screen(m), "引导当前轮次"), "busy slash command submitted")
	noQueuedRequest(t, d)
}

func TestStopDuringDirectDelivery(t *testing.T) {
	m, d, x := ownerFixture(t)
	x.logicalID = "L"
	x.snapshot.Meta.LogicalID = "L"
	x.snapshot.Meta.Busy = true
	x.snapshot.Meta.PendingOperations = []proto.OperationStatus{
		{OperationID: "run", LogicalID: "L", State: "accepted", Seq: 5},
		{OperationID: "later", LogicalID: "L", State: "send_attempting", Seq: 2},
	}

	// Esc while busy sends guarded session.abort for the running operation.
	d.on(proto.MethodSessionAbort, fixedReply(struct{}{}, nil))
	press(t, m, key(tea.KeyEscape))
	var abortRef proto.SessionRef
	expect(t, d, proto.MethodSessionAbort, &abortRef)
	require.That(t, abortRef.Session == x.session && abortRef.Operation == "run" && abortRef.BindingEpoch != nil && *abortRef.BindingEpoch == 4, abortRef)
	noQueuedRequest(t, d)
}
