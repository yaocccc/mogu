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

func TestNativeDequeueEvidence(t *testing.T) {
	for index, path := range []string{"first", "secondary"} {
		for _, mode := range []string{"reject", "partial", "delay"} {
			t.Run(path+"/"+mode, func(t *testing.T) {
				t.Setenv("MOGU_TEST_CLEAR", mode)
				p := piScenarioFixture(t, "Queues", index)
				p.hold()
				op, err := p.submit("input", "steer", "unchanged")
				require.That(t, err == nil && op.State == "accepted", op, err)
				ref := proto.SessionRef{Session: p.h}
				p.observer.until(p.h, 5*time.Second, func(s proto.Snapshot) bool {
					return s.Meta.Actions.Dequeue && slices.Equal(s.Meta.Steering, []string{"unchanged"})
				})
				id := p.w.send(proto.MethodSessionDequeue, ref)
				var out proto.DequeueResult
				switch mode {
				case "delay":
					p.observer.until(p.h, 5*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Steering) == 0 })
					p.observer.fails(proto.CodeBusy, proto.MethodSessionDequeue, ref)
					p.observer.fails(proto.CodeBusy, proto.MethodSessionAbort, proto.SessionRef{Session: p.h, Operation: "run"})
					require.That(t, len(p.journal("abort")) == 0 && !p.observer.snapshot(p.h).Meta.QueuePaused, "interrupt crossed withdrawal")
					p.emit(`{"type":"agent_settled"}`)
					p.emit(`{"type":"fixture_clear_response"}`)
					err = p.w.wait(id, &out)
					require.That(t, err == nil && slices.Equal(out.Steering, []string{"unchanged"}), err, out)
					p.awaitOp("run", "completed")
					withdrawn := p.awaitOp("input", "failed")
					require.That(t, withdrawn.Reason == "dequeued" && withdrawn.Seq > op.Seq, withdrawn)
				case "partial":
					err = p.w.wait(id, &out)
					require.That(t, err != nil && err.Code == proto.CodeUnknown, err, out)
					p.emit(`{"type":"agent_settled"}`)
					p.awaitOp("run", "completed")
					uncertain := p.op("input")
					require.That(t, uncertain.State == "accepted" && uncertain.Reason == "terminal_unknown" && uncertain.Seq > op.Seq, uncertain)
				case "reject":
					err = p.w.wait(id, &out)
					require.That(t, err != nil && err.Code == proto.CodeBackend, err, out)
					m := p.observer.snapshot(p.h).Meta
					still := p.op("input")
					require.That(t, still.State == "accepted" && still.Seq == op.Seq && m.Actions.Dequeue &&
						slices.Equal(m.Steering, []string{"unchanged"}), still, m)
				}
				_, inputs := p.piCalls(t)
				require.That(t, len(p.journal("clear_queue")) == 1 && slices.Equal(inputs, []string{"/controller-hold", "unchanged"}), inputs)
			})
		}
	}
}

func TestNativeFollowUpAdmission(t *testing.T) {
	for index, path := range []string{"first", "secondary"} {
		t.Run(path, func(t *testing.T) {
			p := piScenarioFixture(t, "Queues", index)
			p.hold()
			follow, err := p.submit("input", "followUp", "native followup")
			require.That(t, err == nil && follow.State == "accepted", follow, err)
			later, err := p.submit("later", "next", "daemon next")
			require.That(t, err == nil && later.State == "queued", later, err)
			pending := p.check("approval", func(s proto.Snapshot) bool {
				return len(s.Meta.Dialogs) == 1 && slices.Equal(s.Meta.FollowUp, []string{"native followup"})
			}).Meta
			edgeAnswer(p.w, p.h, pending.Dialogs[0])
			p.check("authorized, not drained", func(s proto.Snapshot) bool {
				return len(s.Meta.Dialogs) == 0 && len(s.Meta.FollowUp) == 1
			})
			require.That(t, p.op("input").State == "accepted" && p.op("later").State == "queued", "approval is not settlement")
			p.emit(`{"type":"fixture_drain_followup"}`)
			p.awaitOp("later", "completed")
			done := p.op("input")
			require.That(t, done.State == "completed" && done.Seq > follow.Seq && p.op("run").State == "completed", done)
			_, inputs := p.piCalls(t)
			answers := p.journal("extension_ui_response")
			require.That(t, slices.Equal(inputs, []string{"/controller-hold", "native followup", "daemon next"}) &&
				len(answers) == 1 && answers[0]["id"] == "queue-approval" && answers[0]["confirmed"] == true &&
				len(p.journal("clear_queue")) == 0, inputs, answers)
		})
	}
}

func TestRoutedPiDequeue(t *testing.T) {
	e := queueEdgeFixture(t)
	m := e.warmPi(t, "warm", "first")
	h, v := m.Session, m.SelectionVersion
	e.submit(h, e.pi, "run", "/fixture-hold", v, "accepted")
	for _, intent := range []string{"steer", "followUp"} {
		op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: h, RouteID: e.pi, ExpectedSelectionVersion: &v, OperationID: intent, Intent: intent, Text: intent})
		require.That(t, op.State == "accepted", op)
	}
	s := e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 1 && len(s.Meta.Steering) == 1 && len(s.Meta.FollowUp) == 1
	})
	ref := proto.SessionRef{Session: h}
	e.w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: m.LogicalID}, nil)
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionDequeue, ref)
	e.w.call(proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: m.LogicalID}, nil)
	result := callResult[proto.DequeueResult](e.connect(t), proto.MethodSessionDequeue, ref)
	require.That(t, slices.Equal(result.Steering, []string{"steer"}) && slices.Equal(result.FollowUp, []string{"followUp"}), result)
	m = e.w.snapshot(h).Meta
	require.That(t, len(m.Steering)+len(m.FollowUp) == 0 && !m.QueuePaused && len(m.PendingOperations) == 1 && m.PendingOperations[0].OperationID == "run", m)
	require.That(t, e.op("run").State == "accepted", "running prompt was withdrawn")
	again := callResult[proto.DequeueResult](e.w, proto.MethodSessionDequeue, ref)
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
	opened := e.newEdgeSession(e.cx, "codex")
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionDequeue, proto.SessionRef{Session: opened.Session})
}

func TestRoutedPiDequeueCold(t *testing.T) {
	e, m := reopenPiAfterText(t)
	n := starts(t, e.root)
	result := callResult[proto.DequeueResult](e.w, proto.MethodSessionDequeue, proto.SessionRef{Session: m.Session})
	require.That(t, len(result.Steering)+len(result.FollowUp) == 0 && starts(t, e.root) == n, result)
}
