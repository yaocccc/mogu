//go:build linux

package daemon_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Tool details are display data, not evidence of process activity. This
// session has neither a Worker plugin nor a tool named worker.
func TestPiOpaqueToolDetailsIdle(t *testing.T) {
	t.Parallel()
	p := piScenarioFixture(t, "Idle", 1)
	p.hold()
	p.emit(
		`{"type":"tool_execution_start","toolName":"inspect","toolCallId":"x","args":{}}`,
		`{"type":"tool_execution_end","toolName":"inspect","toolCallId":"x","result":{"content":[{"type":"text","text":"done"}],"details":{"background":true,"originToolCallId":"x","batchId":"b","revision":1}}}`,
	)
	p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool {
		i, ok := toolItem(s.Items, "inspect")
		return ok && i.HasResult && !i.Running && i.Text == "done"
	})
	p.emit(`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"settled"}]}}`, `{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
	p.w.until(p.h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })
}

func TestRouteNativeToolResultUsage(t *testing.T) {
	t.Parallel()
	p := piScenarioFixture(t, "Workers", 1)
	p.hold()
	const receipt = `{"kind":"worker-ui","background":true,"originToolCallId":"parent","batchId":"batch","revision":1,"tasks":[{"index":0,"usage":{"turns":1,"lastInput":4,"output":1}}]}`
	const result = `"content":[{"type":"text","text":"receipt"}],"details":` + receipt
	check := func(s proto.Snapshot, input, output float64) {
		t.Helper()
		i, ok := toolItem(s.Items, "worker")
		require.That(t, ok && i.ToolID == "parent" && i.HasResult && !i.Running && !i.Error && i.Text == "receipt", i)
		var v struct{ Revision int }
		require.NoError(t, json.Unmarshal(i.Details, &v))
		require.That(t, v.Revision == 1 && s.Meta.Working.Input == input && s.Meta.Working.Output == output, string(i.Details), s.Meta.Working)
	}
	barrier := func(turn int) proto.Snapshot {
		t.Helper()
		p.emit(fmt.Sprintf(`{"type":"turn_start","turnIndex":%d}`, turn-1))
		return p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool {
			return s.Meta.Busy && s.Meta.Working.Active && s.Meta.Working.Turn == turn
		})
	}
	p.emit(
		`{"type":"message_end","message":{"role":"assistant","usage":{"output":0},"stopReason":"toolUse","content":[{"type":"toolCall","id":"parent","name":"worker","arguments":{}}]}}`,
		`{"type":"tool_execution_start","toolCallId":"parent","toolName":"worker","args":{}}`,
		`{"type":"tool_execution_end","toolCallId":"parent","toolName":"worker","result":{`+result+`}}`,
	)
	live := barrier(2)
	check(live, 4, 1)
	// A duplicate completion must not replace the native result or count usage twice.
	p.emit(
		`{"type":"tool_execution_end","toolCallId":"parent","toolName":"worker","result":{"content":[{"type":"text","text":"duplicate"}],"details":{"kind":"worker-ui","batchId":"batch","revision":2,"tasks":[{"index":0,"usage":{"turns":2,"lastInput":99,"output":77}}]}}}`,
		`{"type":"message_end","message":{"role":"toolResult","toolCallId":"parent","toolName":"worker","isError":false,`+result+`}}`)
	check(barrier(3), 4, 1)
	p.emit(`{"type":"message_end","message":{"role":"assistant","usage":{"output":0},"content":[{"type":"text","text":"done"}]}}`, `{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
	// The user cursor changes only when native history replaces the preview.
	check(p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && len(s.Items) == 3 && s.Items[0].ID != live.Items[0].ID
	}), 4, 1)
	op, err := p.submit("again", "next", "/controller-hold")
	require.That(t, err == nil && op.State == "accepted", err, op)
	check(barrier(1), 0, 0)
	p.emit(`{"type":"message_end","message":{"role":"assistant","usage":{"output":0},"content":[{"type":"text","text":"again done"}]}}`, `{"type":"agent_settled"}`)
	p.awaitOp("again", "completed")
	p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && p.s.SessionRefreshIdle(p.h)
	})

	// A plugin can account for opaque result details without preventing a normal close.
	p.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: p.h}, nil)
	require.That(t, p.w.snapshot(p.h).Meta.Phase == proto.PhaseCold)
}
