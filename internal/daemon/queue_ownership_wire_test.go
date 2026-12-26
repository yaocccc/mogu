//go:build linux

package daemon_test

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestNextStartsAfterSettlement(t *testing.T) {
	t.Parallel()
	for index, path := range []string{"first", "secondary"} {
		for _, ack := range []string{"before", "after"} {
			t.Run(path+"/"+ack, func(t *testing.T) {
				p := piScenarioFixture(t, "Queues", index)
				p.hold()
				op := p.submitNext(p.h, "second", "/controller-before-ack")
				require.That(t, op.State == "queued", op)
				p.requirePiInputs(t, "/controller-hold")
				p.emit(`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"settled"}]}}`, `{"type":"agent_settled"}`)
				marker := func(name string) {
					t.Helper()
					p.observer.until(p.h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == name })
				}
				marker("draft sent")
				require.That(t, p.op("run").State == "completed" && p.op("second").State == "send_attempting")
				if ack == "after" {
					p.emit(`{"type":"agent_settled","aborted":true}`, `{"type":"fixture_marker","name":"second run ended"}`)
					marker("second run ended")
					require.That(t, p.op("second").State == "send_attempting", "settled before ACK")
				}
				p.emit(`{"type":"fixture_prompt_response","success":true,"data":{"disposition":"started"}}`)
				if ack == "before" {
					p.awaitOp("second", "accepted")
					m := p.activePiMeta(p.h)
					err := p.call(proto.MethodSessionAbort, proto.SessionRef{Session: p.h, Operation: "run"}, nil)
					require.That(t, err != nil && err.Reason == "stale_operation" && len(p.journal("abort")) == 0, err)
					err = p.call(proto.MethodSessionAbort, proto.SessionRef{Session: p.h, BindingEpoch: &m.BindingEpoch}, nil)
					require.That(t, err == nil && len(p.journal("abort")) == 1, err)
				}
				a, b := p.op("run"), p.awaitOp("second", "failed")
				require.That(t, a.State == "completed" && a.Seq >= 8 && b.Seq >= 8 && b.Reason == "interrupted" && p.w.snapshot(p.h).Meta.QueuePaused, a, b)
				p.requirePiInputs(t, "/controller-hold", "/controller-before-ack")
			})
		}
	}
}

func TestUnexpectedPiQueueAckFencesDelivery(t *testing.T) {
	t.Parallel()
	e, m := controllerPi(t)
	in := localInput(m, e.pi, "ambiguous", "/controller-before-ack")
	peer := recoveryPeer(t, e.fixture)
	id := peer.send(proto.MethodSessionSubmit, in)
	e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == "draft sent" })
	e.submit(m.Session, e.pi, "later", "must not run", "queued")
	e.control(t, e.piControlRef(t), `{"type":"fixture_prompt_response","success":true,"data":{"disposition":"queued"}}`)
	var op proto.OperationStatus
	peer.mustWait(id, &op)
	require.That(t, op.State == "unknown" && e.w.snapshot(m.Session).Meta.QueuePaused, op)
	e.control(t, e.piControlRef(t), `{"type":"agent_settled"}`, `{"type":"fixture_marker","name":"late settlement"}`)
	e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == "late settlement" })
	err := e.w.wait(e.w.send(proto.MethodSessionResumePending, proto.SessionRef{Session: m.Session}), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "reconciliation_required", err)
	require.That(t, e.local(in) == op && e.op("later").State == "queued", "ambiguous delivery retried or settled")
	e.requirePiInputs(t, in.Text)
}
