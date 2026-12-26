//go:build linux

package daemon_test

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestNextStartsAfterSettlement(t *testing.T) {
	for index, path := range []string{"first", "secondary"} {
		for _, ack := range []string{"before", "after"} {
			t.Run(path+"/"+ack, func(t *testing.T) {
				p := piScenarioFixture(t, "Ownership", index)
				p.hold()
				p.emit(`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"settled"}]}}`, `{"type":"agent_settled"}`)
				p.awaitOp("run", "completed")
				p.requirePiInputs(t, "/controller-hold")
				in := localInput(p.view.Meta, p.pi, "second", "/controller-before-ack")
				id := p.w.send(proto.MethodSessionSubmit, in)
				marker := func(name string) {
					t.Helper()
					p.observer.until(p.h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == name })
				}
				marker("draft sent")
				pending := p.op("second")
				require.That(t, p.op("run").State == "completed" && pending.State == "send_attempting", pending)
				requireSubmitBusy(p.observer, localInput(p.view.Meta, p.pi, "third", "not during ACK"))
				replay := callResult[proto.OperationStatus](p.observer, proto.MethodSessionSubmit, in)
				require.That(t, replay == pending, "repeated send changed pending receipt", replay)
				if ack == "after" {
					p.emit(`{"type":"agent_settled","aborted":true}`, `{"type":"fixture_marker","name":"second run ended"}`)
					marker("second run ended")
					require.That(t, p.op("second").State == "send_attempting", "settled before ACK")
				}
				p.emit(`{"type":"fixture_prompt_response","success":true,"data":{"disposition":"started"}}`)
				var op proto.OperationStatus
				p.w.mustWait(id, &op)
				require.That(t, op.State == "accepted" && op.OperationID == in.OperationID, op)
				if ack == "before" {
					p.awaitOp("second", "accepted")
					m := p.activePiMeta(p.h)
					err := p.call(proto.MethodSessionAbort, proto.SessionRef{Session: p.h, Operation: "run"}, nil)
					require.That(t, err != nil && err.Reason == "stale_operation" && len(p.journal("abort")) == 0, err)
					err = p.call(proto.MethodSessionAbort, proto.SessionRef{Session: p.h, BindingEpoch: &m.BindingEpoch}, nil)
					require.That(t, err == nil && len(p.journal("abort")) == 1, err)
				}
				a, b := p.op("run"), p.awaitOp("second", "failed")
				meta := p.w.snapshot(p.h).Meta
				require.That(t, a.State == "completed" && a.Seq == 8 && b.Seq == 8 && b.Reason == "interrupted" &&
					!meta.Busy && len(meta.PendingOperations) == 0, a, b, meta)
				require.That(t, p.local(in) == b, "terminal replay changed receipt")
				p.requirePiDelivery(t, []string{"/controller-hold", "/controller-before-ack"})
			})
		}
	}
}

func TestUnexpectedPiQueueAckFencesDelivery(t *testing.T) {
	e, m := controllerPi(t)
	in := localInput(m, e.pi, "ambiguous", "/controller-before-ack")
	peer := recoveryPeer(t, e.fixture)
	id := peer.send(proto.MethodSessionSubmit, in)
	e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == "draft sent" })
	later := localInput(m, e.pi, "later", "must not run")
	requireSubmitBusy(e.w, later)
	e.control(t, e.piControlRef(t), `{"type":"fixture_prompt_response","success":true,"data":{"disposition":"queued"}}`)
	var op proto.OperationStatus
	peer.mustWait(id, &op)
	require.That(t, op.State == "unknown" && e.w.snapshot(m.Session).Meta.SwitchState == "unknown", op)
	e.control(t, e.piControlRef(t), `{"type":"agent_settled"}`, `{"type":"fixture_marker","name":"late settlement"}`)
	e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == "late settlement" })
	err := e.w.wait(e.w.send(proto.MethodSessionSubmit, later), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "reconciliation_required", err)
	e.w.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: later.OperationID})
	require.That(t, e.local(in) == op && e.op(in.OperationID) == op, "ambiguous delivery retried or settled")
	e.requirePiDelivery(t, []string{in.Text})
}
