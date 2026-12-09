package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Mirrors pi-goui internal/core/ui/working_worker_test.go at the daemon: the
// handle's working line (SessionMeta.Working) adds Worker subtask usage.
func TestWorkingWorkerUsage(t *testing.T) {
	h := newHandle(&Server{}, "", "/fixture")
	now := time.Unix(1700000000, 0)
	apply := func(raw string) { h.working.Apply(json.RawMessage(raw), now) }
	io := func() (float64, float64) { w := h.meta().Working; return w.Input, w.Output }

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
	if in, out := io(); in != 155 || out != 20 {
		t.Fatalf("worker usage: ↑%v ↓%v, want ↑155 ↓20", in, out)
	}
	// A separate batch adds its own tasks even with equal indices.
	apply(`{"type":"tool_execution_end","result":{"details":` + strings.ReplaceAll(details(3, 70), "batch-a", "batch-b") + `}}`)
	if in, out := io(); in != 225 || out != 36 {
		t.Fatalf("second batch: ↑%v ↓%v, want ↑225 ↓36", in, out)
	}
	// A completed turn without lastInput clears the value, never falls back.
	apply(`{"type":"tool_execution_update","partialResult":{"details":` + strings.ReplaceAll(details(4, 0), `,"lastInput":0`, "") + `}}`)
	if in, out := io(); in != 105 || out != 36 {
		t.Fatalf("unknown lastInput: ↑%v ↓%v, want ↑105 ↓36", in, out)
	}
	// Other tool results never count.
	apply(`{"type":"tool_execution_end","toolCallId":"b","result":{"details":{"kind":"bash","tasks":[{"index":0,"usage":{"output":999,"lastInput":999}}]}}}`)
	if in, out := io(); in != 105 || out != 36 {
		t.Fatalf("non-worker result counted: ↑%v ↓%v", in, out)
	}
	// Settled runs are frozen.
	apply(`{"type":"agent_settled"}`)
	apply(`{"type":"tool_execution_update","partialResult":{"details":` + details(9, 900) + `}}`)
	if in, out := io(); in != 105 || out != 36 {
		t.Fatalf("late update changed settled metrics: ↑%v ↓%v", in, out)
	}
	// The next run starts a fresh tracker.
	apply(`{"type":"agent_start"}`)
	if in, out := io(); in != 0 || out != 0 {
		t.Fatalf("worker usage leaked into next run: ↑%v ↓%v", in, out)
	}
	apply(`{"type":"tool_execution_update","partialResult":{"details":` + details(1, 7) + `}}`)
	if in, _ := io(); in != 7 {
		t.Fatalf("fresh tracker not observing: ↑%v", in)
	}
	// Dismiss (idle reclamation of a running handle) also resets it.
	h.working.Dismiss()
	if h.working.Extensions == nil {
		t.Fatal("dismiss dropped the worker tracker")
	}
	if in, out := io(); in != 0 || out != 0 {
		t.Fatalf("dismiss kept worker usage: ↑%v ↓%v", in, out)
	}
}
