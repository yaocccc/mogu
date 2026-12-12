package codex

import "github.com/yaocccc/mogu/internal/daemon/driver"

type tokenCounts struct {
	TotalTokens, InputTokens, OutputTokens *int
}

// One Codex turn can contain many calls to the model. A usage notification
// reports the last call plus thread-wide counters. Only the last call belongs
// to this run on first observation, even on a resumed thread.
type runUsage struct {
	turn                     string
	calls, output            int
	totalOutput, totalTokens *int
	lastTokens, lastOutput   int
}

// A late snapshot must not roll back input usage or the context meter.
func (u *runUsage) stale(turn string, total tokenCounts) bool {
	return u.turn == turn && (total.OutputTokens != nil && u.totalOutput != nil && *total.OutputTokens < *u.totalOutput ||
		total.TotalTokens != nil && u.totalTokens != nil && *total.TotalTokens < *u.totalTokens)
}

func (u *runUsage) apply(turn string, last, total tokenCounts, d *driver.DisplayUpdate) {
	if last.OutputTokens == nil || *last.OutputTokens <= 0 || last.TotalTokens == nil {
		return
	}
	if u.turn != turn {
		*u = runUsage{turn: turn}
	}
	// Repeated notifications can carry the same usage. Prefer monotonic
	// counters, since two real calls can have identical last-call sizes.
	if u.calls > 0 {
		switch {
		case total.OutputTokens != nil && u.totalOutput != nil:
			if *total.OutputTokens <= *u.totalOutput {
				return
			}
		case total.TotalTokens != nil && u.totalTokens != nil:
			if *total.TotalTokens <= *u.totalTokens {
				return
			}
		case *last.TotalTokens == u.lastTokens && *last.OutputTokens == u.lastOutput:
			return
		}
	}
	u.totalOutput, u.totalTokens = total.OutputTokens, total.TotalTokens
	u.lastTokens, u.lastOutput = *last.TotalTokens, *last.OutputTokens
	u.calls++
	u.output += u.lastOutput
	d.ModelCalls = u.calls
	// Published events are immutable, including while a submit ACK is pending.
	output := u.output
	d.OutputTokens = &output
}
