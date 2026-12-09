package worker

import (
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

// Worker usage snapshots are cumulative except lastInput. Key by batch and
// task, not the invocation ID: continuation calls and toolResult messages
// repeat snapshots. Turns orders snapshots so stale ones cannot regress it.
func (w *UsageTracker) Apply(raw json.RawMessage, toolCallID string) {
	var result struct {
		ToolCallID string
		Details    struct {
			Kind, BatchID, OriginToolCallID string
			Tasks                           []struct {
				Index int
				Usage struct{ Output, Turns, LastInput float64 }
			}
		}
	}
	if json.Unmarshal(raw, &result) != nil || result.Details.Kind != "worker-ui" {
		return
	}
	d := result.Details
	id := d.BatchID
	if id == "" {
		id = d.OriginToolCallID
	}
	if id == "" {
		id = result.ToolCallID
	}
	if id == "" {
		id = toolCallID
	}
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

// RunUsage consumes only authoritative tool results of one run; the daemon
// adds its neutral counters to the ordinary assistant usage of the working
// line (it implements runtime.WorkingUsageObserver).
type RunUsage struct{ tracker UsageTracker }

func (u *RunUsage) Observe(raw json.RawMessage) {
	var e struct {
		Type, ToolCallID               string
		PartialResult, Result, Message json.RawMessage
	}
	if json.Unmarshal(raw, &e) != nil {
		return
	}
	switch e.Type {
	case "tool_execution_update":
		u.tracker.Apply(e.PartialResult, e.ToolCallID)
	case "tool_execution_end":
		u.tracker.Apply(e.Result, e.ToolCallID)
	case "message_end":
		u.tracker.Apply(e.Message, "")
	}
}

func (u *RunUsage) Totals() (float64, float64) {
	var input, output float64
	for _, v := range u.tracker {
		input += v.Input
		output += v.Output
	}
	return input, output
}
