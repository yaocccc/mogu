//go:build linux

package daemon_test

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestControllerPiDisplayACK(t *testing.T) {
	for _, result := range []string{"failed", "accepted"} {
		t.Run(result, func(t *testing.T) {
			e, m := controllerPi(t)
			h := m.Session
			observer := recoveryPeer(t, e.fixture)
			// Name updates cross the same event FIFO but do not require a turn ACK.
			noDraft := func(marker string) {
				t.Helper()
				s := observer.until(h, 2*time.Second, func(s proto.Snapshot) bool { return s.Meta.NativeName == marker })
				for _, item := range s.Items {
					require.That(t, item.Role != "assistant", marker, item.Text)
				}
			}
			id := e.w.send(proto.MethodSessionSubmit, localInput(m, e.pi, "early", "/controller-before-ack"))
			noDraft("draft sent")
			ref := e.piControlRef(t)
			var op proto.OperationStatus
			if result == "failed" {
				e.control(t, ref, `{"type":"fixture_prompt_response","success":false,"error":"fixture rejected"}`)
			} else {
				e.control(t, ref, `{"type":"fixture_prompt_response","success":true,"data":{"disposition":"started"}}`)
			}
			err := e.w.wait(id, &op)
			require.That(t, err == nil && op.State == result, err, op)
			if result == "accepted" {
				observer.until(h, 2*time.Second, piScenarioText("draft"))
				e.activePiMeta(h)
				e.submit(h, e.pi, "steer", "continue", "completed")
				e.requirePiDelivery(t, []string{"/controller-before-ack", "continue"}, 1)
				require.That(t, e.op("early") == op, "native steer ended the original turn")
				e.control(t, ref, `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":" continued"}}`)
				observer.until(h, 2*time.Second, piScenarioText("draft continued"))
				return
			}

			// Rejection is not an idle certificate: the observed start still
			// needs its terminal event, even if get_state already reports idle.
			blocked := e.submitNext(h, "blocked", "/controller-late-start")
			require.That(t, blocked.State == "failed" && blocked.Reason == "writer_busy", blocked)
			e.requirePiInputs(t, "/controller-before-ack")
			e.control(t, ref, `{"type":"agent_settled"}`, `{"type":"session_info_changed","name":"settled"}`)
			noDraft("settled")
			require.That(t, e.submitNext(h, "blocked", "/controller-late-start") == blocked)
			e.submit(h, e.pi, "next", "/controller-late-start", "accepted")
			e.requirePiInputs(t, "/controller-before-ack", "/controller-late-start")
			e.control(t, ref,
				`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":" late text"}}`,
				`{"type":"session_info_changed","name":"late sent"}`)
			noDraft("late sent")
			e.control(t, ref, `{"type":"agent_start"}`,
				`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"fresh reply"}}`)
			observer.until(h, 2*time.Second, piScenarioText("fresh reply"))
		})
	}
}
