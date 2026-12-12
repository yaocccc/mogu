//go:build linux

package daemon_test

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestRoutedPiDequeue(t *testing.T) {
	e := queueEdgeFixture(t)
	m := openEdgePi(e)
	h, v := m.Session, m.SelectionVersion
	e.submit(h, e.pi, "warm", "first", v, "accepted")
	e.await(t, "warm", "completed")
	e.submit(h, e.pi, "run", "/fixture-hold", v, "accepted")
	for _, intent := range []string{"steer", "followUp"} {
		var op proto.OperationStatus
		e.w.call(proto.MethodSessionSubmit, proto.SubmitParams{Session: h, RouteID: e.pi, ExpectedSelectionVersion: &v, OperationID: intent, Intent: intent, Text: intent}, &op)
		require.That(t, op.State == "accepted", op)
	}
	s := e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 1 && len(s.Meta.Steering) == 1 && len(s.Meta.FollowUp) == 1
	})
	ref := proto.SessionRef{Session: h}
	e.connect(t).fails(proto.CodeUnavailable, proto.MethodSessionDequeue, ref)
	e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: m.LogicalID}, nil)
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionDequeue, ref)
	e.w.call(proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: m.LogicalID}, nil)
	var result proto.DequeueResult
	e.w.call(proto.MethodSessionDequeue, ref, &result)
	require.That(t, slices.Equal(result.Steering, []string{"steer"}) && slices.Equal(result.FollowUp, []string{"followUp"}), result)
	m = e.w.snapshot(h).Meta
	require.That(t, len(m.Steering)+len(m.FollowUp) == 0 && !m.QueuePaused && len(m.PendingOperations) == 1 && m.PendingOperations[0].OperationID == "run", m)
	require.That(t, e.op("run").State == "accepted", "running prompt was withdrawn")
	var again proto.DequeueResult
	e.w.call(proto.MethodSessionDequeue, ref, &again)
	require.That(t, len(again.Steering)+len(again.FollowUp) == 0, again)
	edgeAnswer(e.w, h, s.Meta.Dialogs[0])
	pid, _ := e.piCalls(t)
	e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)}, `{"type":"agent_settled"}`)
	e.await(t, "run", "completed")
	for _, id := range []string{"steer", "followUp"} {
		op := e.op(id)
		require.That(t, op.State == "failed" && op.Reason == "dequeued", op)
	}
}

func TestDequeueRejectsCodex(t *testing.T) {
	e := queueEdgeFixture(t)
	var opened proto.SessionOpened
	e.w.call(proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, RouteID: e.cx, CreationID: "codex"}, &opened)
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionDequeue, proto.SessionRef{Session: opened.Session.Session})
}

func TestRoutedPiDequeueCold(t *testing.T) {
	e, m := reopenPiAfterText(t)
	n := starts(t, e.root)
	var result proto.DequeueResult
	e.w.call(proto.MethodSessionDequeue, proto.SessionRef{Session: m.Session}, &result)
	require.That(t, len(result.Steering)+len(result.FollowUp) == 0 && starts(t, e.root) == n, result)
}
