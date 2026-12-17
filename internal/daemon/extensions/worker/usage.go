package worker

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
)

// Ported from pi-goui internal/extensions/worker/usage.go (UsageTracker) and
// internal/extensions/hostui/session.go (Usage.Observe/Totals).

// UsageTracker projects Worker snapshots for the host status line: Input is
// the latest completed turn's full input (lastInput), Output is cumulative.
// It never modifies execution accounting or persisted task results.
type Usage struct{ Input, Output, Turns float64 }
type UsageTracker map[string]Usage

func nonnegative(n float64) float64 {
	if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return 0
	}
	return n
}

type usageDetails struct {
	Kind, BatchID, OriginToolCallID string
	Tasks                           []struct {
		Index int
		Usage struct{ Output, Turns, LastInput float64 }
	}
}

func (w *UsageTracker) Apply(raw json.RawMessage, toolCallID string) {
	var result struct {
		ToolCallID string
		Details    usageDetails
	}
	if json.Unmarshal(raw, &result) == nil {
		w.observe(result.Details, cmp.Or(result.ToolCallID, toolCallID))
	}
}

// ApplyDetails avoids walking the result's content again on live tool events.
func (w *UsageTracker) ApplyDetails(details json.RawMessage, toolCallID string) {
	var d usageDetails
	if len(details) != 0 && json.Unmarshal(details, &d) == nil {
		w.observe(d, toolCallID)
	}
}

// Worker usage snapshots are cumulative except lastInput. Key by batch and
// task, not the invocation ID: continuation calls and toolResult messages
// repeat snapshots. Turns orders snapshots so stale ones cannot regress it.
func (w *UsageTracker) observe(d usageDetails, toolCallID string) {
	if d.Kind != "worker-ui" {
		return
	}
	id := cmp.Or(d.BatchID, d.OriginToolCallID, toolCallID)
	if id == "" {
		return
	}
	if *w == nil {
		*w = make(map[string]Usage)
	}
	for _, task := range d.Tasks {
		key := fmt.Sprintf("%s:%d", id, task.Index)
		old, seen := (*w)[key]
		u := task.Usage
		turns := nonnegative(u.Turns)
		if seen && turns < old.Turns {
			continue // stale snapshot from an earlier turn
		}
		// Missing lastInput means the latest turn is unknown: never substitute
		// cumulative input or an earlier turn. Same-turn snapshots carry the
		// same settled lastInput, so taking the newest is idempotent.
		(*w)[key] = Usage{
			Input:  nonnegative(u.LastInput),
			Output: math.Max(old.Output, nonnegative(u.Output)),
			Turns:  turns,
		}
	}
}

func (u UsageTracker) Totals() (float64, float64) {
	var input, output float64
	for _, v := range u {
		input += v.Input
		output += v.Output
	}
	return input, output
}
