package agy

import (
	"encoding/json"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/view"
)

// The reply can leave the client's pending map before the event pump drains
// earlier updates. Its sequence fence distinguishes those from late updates.
type promptState struct {
	id          uint64
	frameSeq    uint64
	emitted     bool   // preserve execution evidence after the projector is retired
	lostHandoff bool   // successor evidence may have been dropped during shutdown
	firstDialog uint64 // first valid reverse request after write, in event order
	replied     chan struct{}
	afterSeq    uint64 // published by closing replied
	latest      *driver.RequestUsage
	finalText   string
}

func parseTurnUsage(raw json.RawMessage) *driver.RequestUsage {
	var u struct {
		Input   *int `json:"inputTokens"`
		Output  *int `json:"outputTokens"`
		Read    *int `json:"cachedReadTokens"`
		Write   *int `json:"cachedWriteTokens"`
		Thought *int `json:"thoughtTokens"`
		Total   *int `json:"totalTokens"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &u) != nil ||
		u.Input == nil || u.Output == nil || u.Read == nil || u.Total == nil {
		return nil
	}
	// Working counters must be exact even after conversion to float64.
	if *u.Input < 0 || *u.Output < 0 || *u.Read < 0 || *u.Total < *u.Output || int64(*u.Total) >= 1<<53 ||
		u.Write != nil && *u.Write != 0 ||
		u.Thought != nil && (*u.Thought < 0 || *u.Thought > *u.Output) {
		return nil
	}
	// Recorded 1.6.4 totals include cached reads and count thoughts within
	// output. Nonzero cache writes have no verified accounting rule.
	// Compare by subtraction to avoid overflow.
	prompt := *u.Total - *u.Output
	if prompt-*u.Input != *u.Read {
		return nil
	}
	return &driver.RequestUsage{Input: prompt, Output: *u.Output}
}

func (b *binding) handleUsageUpdate(ev rpcEvent) {
	// Context occupancy and request totals are independently optional.
	var env struct {
		Update struct {
			Used *int `json:"used"`
			Size *int `json:"size"`
		} `json:"update"`
	}
	var state driver.StateUpdate
	if json.Unmarshal(ev.Params, &env) == nil {
		used, size := env.Update.Used, env.Update.Size
		if used != nil && size != nil && *used >= 0 && *size > 0 {
			pct := float64(*used) * 100 / float64(*size)
			state.Stats = &view.Stats{ContextTokens: used, ContextPercent: &pct, ContextWindow: *size}
		}
	}
	var meta struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			Meta struct {
				Antigravity struct {
					TurnUsage json.RawMessage `json:"turnUsage"`
				} `json:"antigravity"`
			} `json:"_meta"`
		} `json:"update"`
	}
	var usage *driver.RequestUsage
	if json.Unmarshal(ev.Params, &meta) == nil && meta.SessionID == b.sessionID {
		usage = parseTurnUsage(meta.Update.Meta.Antigravity.TurnUsage)
	}

	b.mu.Lock()
	var op string
	if b.projectionWindowLocked().contains(ev.FrameSeq, ev.Seq) && b.proj.rpc != nil {
		op = b.proj.op
		if state.Stats != nil {
			b.proj.emitted = true // context signal, independent of token telemetry
		}
		if usage != nil {
			b.proj.rpc.latest = usage
		}
	} else {
		// Context occupancy still applies to the session, not to this prompt.
		usage = nil
	}
	b.mu.Unlock()
	if state.Stats != nil || usage != nil {
		b.emit(driver.Event{Kind: driver.StateUpdated, OperationID: op, State: &state, Usage: usage})
	}
}
