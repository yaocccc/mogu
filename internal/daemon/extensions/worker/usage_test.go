package worker

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestRunUsageKeysAndOrdering(t *testing.T) {
	var u UsageTracker
	w := session.WorkingState{Active: true, Extensions: &u}
	obs := func(s string) { w.Apply(json.RawMessage(s), time.Time{}) }
	// Batch id falls back to the origin call, then the result's and event's call id.
	obs(`{"type":"tool_execution_end","toolCallId":"evt","result":{"details":{"kind":"worker-ui","tasks":[{"index":0,"usage":{"output":5,"turns":1,"lastInput":10}}]}}}`)
	obs(`{"type":"tool_execution_end","toolCallId":"other","result":{"details":{"kind":"worker-ui","originToolCallId":"orig","tasks":[{"index":0,"usage":{"output":3,"turns":1,"lastInput":4}}]}}}`)
	in, out := u.Totals()
	require.Thatf(t, in == 14 && out == 8, "got ↑%v ↓%v", in, out)
	// Output never regresses; malformed and negative values count as zero.
	obs(`{"type":"tool_execution_update","toolCallId":"evt","partialResult":{"details":{"kind":"worker-ui","tasks":[{"index":0,"usage":{"output":2,"turns":1,"lastInput":-3}}]}}}`)
	obs(`{"type":"tool_execution_update","partialResult":"garbage"}`)
	obs(`not json`)
	in, out = u.Totals()
	require.Thatf(t, in == 4 && out == 8, "got ↑%v ↓%v", in, out)
	// Results without any identifier are ignored.
	obs(`{"type":"message_end","message":{"role":"toolResult","details":{"kind":"worker-ui","tasks":[{"index":0,"usage":{"output":50}}]}}}`)
	_, out = u.Totals()
	require.Thatf(t, out == 8, "anonymous snapshot counted: %v", out)
}
