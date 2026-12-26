//go:build linux

package daemon_test

import (
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiMalformedDisplayQueue(t *testing.T) {
	t.Parallel()
	for index, name := range []string{"first", "secondary"} {
		t.Run(name, func(t *testing.T) {
			p := piScenarioFixture(t, "MalformedDisplay", index)
			p.hold()
			next, err := p.submit("later", "next", "must not run")
			require.That(t, err == nil && next.State == "queued", err, next)
			p.emit(
				`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"partial"}],"stopReason":"error"},"assistantMessageEvent":{"contentIndex":"invalid"}}`,
				`{"type":"agent_settled"}`,
			)
			op := p.awaitOp("run", "failed")
			require.That(t, op.Reason == "turn_failed", op)
			later := callResult[proto.OperationStatus](p.w, proto.MethodOperationsGet, proto.OperationRef{OperationID: "later"})
			s, _ := p.snapshot(p.w)
			_, prompts := p.piCalls(t)
			require.That(t, later.State == "queued" && later.Seq == next.Seq && s.Meta.QueuePaused &&
				slices.Equal(prompts, []string{"/controller-hold"}), later, s.Meta.QueuePaused, prompts)
		})
	}
}
