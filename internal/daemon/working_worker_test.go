package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

// Mirrors pi-goui internal/core/ui/working_worker_test.go at the daemon: the
// handle's working line (SessionMeta.Working) adds Worker subtask usage.
func TestWorkingWorkerUsage(t *testing.T) {
	h := newHandle(&Server{}, "", "/fixture")
	now := time.Unix(1700000000, 0)
	apply := func(raw string) { h.working.Apply(json.RawMessage(raw), now) }
	check := func(in, out float64) {
		t.Helper()
		w := h.meta().Working
		require.Thatf(t, w.Input == in && w.Output == out, "worker usage: ↑%v ↓%v, want ↑%v ↓%v", w.Input, w.Output, in, out)
	}

	apply(`{"type":"agent_start"}`)
	apply(`{"type":"message_end","message":{"role":"assistant","id":"m1","timestamp":1,"content":[{"type":"text","text":"x"}],"usage":{"input":35,"output":4}}}`)
	details := func(turns, last int) string {
		return fmt.Sprintf(`{"kind":"worker-ui","batchId":"batch-a","tasks":[{"index":0,"usage":{"input":%d,"cacheRead":20,"cacheWrite":5,"output":10,"turns":%d,"lastInput":%d}},{"index":1,"usage":{"input":30,"output":6}}]}`, 1000*turns, turns, last)
	}
	// Turn 2 shrinks below turn 1 (compaction); a late turn-1 snapshot is stale.
	for _, d := range []string{details(1, 500), details(2, 120), details(1, 500)} {
		apply(`{"type":"tool_execution_update","toolCallId":"start","partialResult":{"details":` + d + `}}`)
	}
	// Repeated copies of the same snapshot (end + toolResult) are not added again.
	apply(`{"type":"tool_execution_end","toolCallId":"continue","result":{"details":` + details(2, 120) + `}}`)
	apply(`{"type":"message_end","message":{"role":"toolResult","toolCallId":"continue","details":` + details(2, 120) + `}}`)
	// Main last turn 35 + worker task 0 last turn 120; task 1 has no lastInput.
	check(155, 20)
	// A separate batch adds its own tasks even with equal indices.
	apply(`{"type":"tool_execution_end","result":{"details":` + strings.ReplaceAll(details(3, 70), "batch-a", "batch-b") + `}}`)
	check(225, 36)
	// A completed turn without lastInput clears the value, never falls back.
	apply(`{"type":"tool_execution_update","partialResult":{"details":` + strings.ReplaceAll(details(4, 0), `,"lastInput":0`, "") + `}}`)
	check(105, 36)
	// Other tool results never count.
	apply(`{"type":"tool_execution_end","toolCallId":"b","result":{"details":{"kind":"bash","tasks":[{"index":0,"usage":{"output":999,"lastInput":999}}]}}}`)
	check(105, 36)
	// Settled runs are frozen.
	apply(`{"type":"agent_settled"}`)
	apply(`{"type":"tool_execution_update","partialResult":{"details":` + details(9, 900) + `}}`)
	check(105, 36)
	// The next run starts a fresh tracker.
	apply(`{"type":"agent_start"}`)
	check(0, 0)
	apply(`{"type":"tool_execution_update","partialResult":{"details":` + details(1, 7) + `}}`)
	require.That(t, h.meta().Working.Input == 7, "fresh tracker not observing")
	// Dismiss (idle reclamation of a running handle) also resets it.
	h.working.Dismiss()
	require.That(t, h.working.Extensions != nil, "dismiss dropped the worker tracker")
	check(0, 0)
}
