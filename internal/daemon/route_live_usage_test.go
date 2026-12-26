//go:build linux

package daemon_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestRouteLiveToolUsage(t *testing.T) {
	t.Parallel()
	const start = `{"type":"tool_execution_start","toolCallId":"parent","toolName":"worker","args":{}}`
	const partial = `{"type":"tool_execution_update","toolCallId":"parent","toolName":"worker","partialResult":{"details":{"kind":"worker-ui","tasks":[{"index":0,"usage":{"turns":1,"lastInput":12,"output":34}}]}}}`
	const done = `{"kind":"worker-ui","tasks":[{"index":0,"status":"completed","usage":{"turns":2,"lastInput":8,"output":42}}]}`
	const final = `{"type":"tool_execution_end","toolCallId":"parent","toolName":"worker","result":{"details":` + done + `}}`
	// An indexed turn is an ordered barrier, even when the expected totals
	// did not change. No tool result has been persisted at the first checks.
	check := func(p *piScenarioRun, turn int, input, output float64) {
		p.t.Helper()
		p.emit(fmt.Sprintf(`{"type":"turn_start","turnIndex":%d}`, turn-1))
		w := p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool {
			return s.Meta.Working.Active && s.Meta.Working.Turn == turn
		}).Meta.Working
		require.Thatf(p.t, w.Input == input && w.Output == output, "turn %d: got ↑%v ↓%v, want ↑%v ↓%v", turn, w.Input, w.Output, input, output)
	}
	const first = `{"type":"tool_execution_update","toolCallId":"parent","toolName":"worker","partialResult":{"details":{"kind":"worker-ui","tasks":[{"index":0,"usage":{"turns":1,"lastInput":99,"output":4}}]}}}`
	for _, tc := range []struct {
		name, event string
		input       float64
	}{
		{"UnnamedPartial", `{"type":"tool_execution_update","toolCallId":"parent","partialResult":{"details":{"kind":"worker-ui","tasks":[{"index":0,"usage":{"turns":2,"lastInput":12,"output":34}}]}}}`, 12},
		{"UnnamedFinal", `{"type":"tool_execution_end","toolCallId":"parent","result":{"details":{"kind":"worker-ui","tasks":[{"index":0,"status":"completed","usage":{"turns":2,"output":34}}]}}}`, 0},
	} {
		for index, path := range []string{"Direct", "Routed"} {
			if index == 0 && tc.name == "UnnamedFinal" {
				continue
			}
			t.Run(tc.name+"/"+path, func(t *testing.T) {
				t.Parallel()
				p := piScenarioFixture(t, "Workers", index)
				p.hold()
				p.emit(start, first)
				check(p, 1, 99, 4)
				p.emit(tc.event)
				check(p, 2, tc.input, 34)
			})
		}
	}
	t.Run("Workers", func(t *testing.T) {
		t.Parallel()
		p := piScenarioFixture(t, "Workers", 1)
		p.hold()
		p.emit(start, partial)
		check(p, 1, 12, 34)
		p.emit(final)
		check(p, 2, 8, 42)
		p.emit(final, `{"type":"message_end","message":{"role":"toolResult","toolCallId":"parent","toolName":"worker","content":[],"details":`+done+`}}`)
		// A late turn-1 report must not restore the larger input.
		p.emit(partial)
		check(p, 3, 8, 42)
		p.emit(`{"type":"auto_retry_start"}`, `{"type":"agent_start"}`)
		check(p, 4, 8, 42)
		// A collect call can report the original call's task again.
		p.emit(`{"type":"tool_execution_end","toolCallId":"collect","toolName":"worker","result":{"details":{"kind":"worker-ui","originToolCallId":"parent","tasks":[{"index":0,"usage":{"turns":3,"lastInput":7,"output":50}}]}}}`)
		check(p, 5, 7, 50)
		// The same task index on an unrelated call is independent.
		p.emit(`{"type":"tool_execution_end","toolCallId":"other","toolName":"worker","result":{"details":` + done + `}}`)
		check(p, 6, 15, 92)
		p.emit(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`, `{"type":"agent_settled"}`)
		p.awaitOp("run", "completed")
		p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy })
		op, err := p.submit("again", "next", "/controller-hold")
		require.That(t, err == nil && op.State == "accepted", err, op)
		p.emit(start, partial)
		check(p, 1, 12, 34)
	})
	for _, tc := range []struct {
		name, scenario string
		input, output  float64
	}{
		{"ReopenWorkers", "Workers", 12, 34},
		{"ReopenNoDeclaration", "Stream", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := piScenarioFixture(t, tc.scenario, 1)
			// Close, unsubscribe both readers, cold-open and continue the saved session.
			p.reopen()
			starts := p.journal("start")
			require.That(t, len(starts) == 2 && starts[0]["pid"] != starts[1]["pid"], starts)
			p.hold()
			p.emit(start, partial)
			check(p, 1, tc.input, tc.output)
		})
	}
	t.Run("NoDeclaration", func(t *testing.T) {
		t.Parallel()
		p := piScenarioFixture(t, "Stream", 1)
		p.hold()
		p.emit(start, partial, final)
		check(p, 1, 0, 0)
	})
}
