package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

// SessionMeta.Working includes Worker subtask usage.
func TestWorkingWorkerUsage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, testWorkingWorkerUsage)
}

func testWorkingWorkerUsage(t *testing.T) {
	s := workerUsageServer(t)
	h := newHandle(s, "", "/fixture")
	now := time.Unix(1700000000, 0)
	working := newPiTestWorking(s)
	project := func() {
		v := working.View()
		h.routes.live.state.Working = &v
	}
	apply := func(raw string) {
		working.Apply(json.RawMessage(raw), now)
		project()
	}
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
		apply(`{"type":"tool_execution_update","toolName":"worker","toolCallId":"start","partialResult":{"details":` + d + `}}`)
	}
	check(155, 20)
	// Repeated copies of the same snapshot (end + toolResult) are not added again.
	apply(`{"type":"tool_execution_end","toolName":"worker","toolCallId":"continue","result":{"details":` + details(2, 120) + `}}`)
	apply(`{"type":"message_end","message":{"role":"toolResult","toolName":"worker","toolCallId":"continue","details":` + details(2, 120) + `}}`)
	// Main last turn 35 + worker task 0 last turn 120; task 1 has no lastInput.
	check(155, 20)
	// A separate batch adds its own tasks even with equal indices.
	apply(`{"type":"tool_execution_end","toolName":"worker","result":{"details":` + strings.ReplaceAll(details(3, 70), "batch-a", "batch-b") + `}}`)
	check(225, 36)
	// A completed turn without lastInput clears the value, never falls back.
	apply(`{"type":"tool_execution_update","toolName":"worker","partialResult":{"details":` + strings.ReplaceAll(details(4, 0), `,"lastInput":0`, "") + `}}`)
	check(105, 36)
	// Neither a mismatched kind nor a different tool with matching details counts.
	apply(`{"type":"tool_execution_end","toolName":"other","toolCallId":"b","result":{"details":` + details(9, 900) + `}}`)
	apply(`{"type":"tool_execution_end","toolName":"worker","toolCallId":"c","result":{"details":{"kind":"bash","tasks":[{"index":0,"usage":{"output":999,"lastInput":999}}]}}}`)
	check(105, 36)
	// Settled runs are frozen.
	apply(`{"type":"agent_settled"}`)
	apply(`{"type":"tool_execution_update","toolName":"worker","partialResult":{"details":` + details(9, 900) + `}}`)
	check(105, 36)
	// The next run starts a fresh tracker.
	apply(`{"type":"agent_start"}`)
	check(0, 0)
	apply(`{"type":"tool_execution_update","toolName":"worker","partialResult":{"details":` + details(1, 7) + `}}`)
	require.That(t, h.meta().Working.Input == 7, "fresh tracker not observing")
	// A run keeps its projection even when the plugin is disabled. The next
	// run must not observe any usage for the same tool or retain old totals.
	require.NoError(t, s.plugins.manager.Reload(nil))
	apply(`{"type":"tool_execution_update","toolName":"worker","partialResult":{"details":` + details(2, 15) + `}}`)
	check(15, 16)
	apply(`{"type":"agent_settled"}`)
	apply(`{"type":"agent_start"}`)
	apply(`{"type":"tool_execution_update","toolName":"worker","partialResult":{"details":` + details(1, 7) + `}}`)
	check(0, 0)
	apply(`{"type":"agent_settled"}`)
	require.NoError(t, s.plugins.manager.Reload([]string{"worker"}))
	apply(`{"type":"agent_start"}`)
	apply(`{"type":"tool_execution_update","toolName":"worker","partialResult":{"details":` + details(1, 7) + `}}`)
	check(7, 16)
	// Dismiss (idle reclamation of a running handle) also resets it.
	working.Reset()
	project()
	require.That(t, working.Extensions != nil, "dismiss dropped the usage observer")
	check(0, 0)
}
