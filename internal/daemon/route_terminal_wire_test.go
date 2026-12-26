//go:build linux

package daemon_test

import (
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiMalformedDisplayDelivery(t *testing.T) {
	for index, name := range []string{"first", "secondary"} {
		t.Run(name, func(t *testing.T) {
			p := piScenarioFixture(t, "MalformedDisplay", index)
			p.hold()
			in := localInput(p.view.Meta, p.pi, "adjust", "already delivered")
			delivered := p.local(in)
			require.That(t, delivered.State == "completed" && delivered.Seq == 8 && p.op("run").State == "accepted", delivered)
			p.emit(
				`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"partial"}],"stopReason":"error"},"assistantMessageEvent":{"contentIndex":"invalid"}}`,
				`{"type":"agent_settled"}`,
			)
			op := p.awaitOp("run", "failed")
			require.That(t, op.Reason == "turn_failed", op)
			stored := callResult[proto.OperationStatus](p.w, proto.MethodOperationsGet, proto.OperationRef{OperationID: in.OperationID})
			s, _ := p.snapshot(p.w)
			require.That(t, stored == delivered && !s.Meta.Busy && len(s.Meta.PendingOperations) == 0, stored, s.Meta)
			require.That(t, p.local(in) == delivered, "error caused duplicate delivery")
			p.requirePiDelivery(t, []string{"/controller-hold", in.Text}, 1)
		})
	}
}
