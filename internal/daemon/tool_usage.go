package daemon

import (
	"cmp"
	"encoding/json"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/maputil"
)

// These hooks receive Pi events and native Pi history, not Codex rollouts.
// Snapshot accounting ported from pi-goui internal/extensions/worker/usage.go
// and internal/extensions/hostui/session.go. Each run holds its declarations
// until reset so reloads never mix different keys or counters.
type toolUsage struct {
	views *toolview.Registry
	live  map[toolUsageKey]toolview.Live
}

type toolUsageKey struct{ name, id string }

func newToolUsage(views *toolview.Registry) session.WorkingUsageObserver {
	return &toolUsage{views: views}
}

// Apply receives message_end, where the tool identity is on the message itself.
func (u *toolUsage) Apply(raw json.RawMessage, callID string) {
	var m struct {
		ToolName, ToolCallID string
		Details              json.RawMessage
	}
	if json.Unmarshal(raw, &m) == nil {
		u.ApplyToolDetails(m.ToolName, cmp.Or(m.ToolCallID, callID), m.Details)
	}
}

func (u *toolUsage) ApplyToolDetails(name, callID string, details json.RawMessage) {
	live, _ := u.views.Usage("pi", name, callID, details)
	for _, v := range live {
		key := toolUsageKey{name, v.ID}
		old := u.live[key]
		if v.Turns < old.Turns {
			continue
		}
		// Only output is cumulative. Compaction or missing data can shrink
		// the latest turn's input, including all the way to zero.
		v.Output = max(old.Output, v.Output)
		maputil.Put(&u.live, key, v)
	}
}

func (u *toolUsage) Totals() (float64, float64) {
	var input, output float64
	for _, v := range u.live {
		input += v.Input
		output += v.Output
	}
	return input, output
}

func toolActivity(views *toolview.Registry) session.ToolActivityReader {
	return func(name, callID string, details json.RawMessage) []session.ToolActivity {
		_, final := views.Usage("pi", name, callID, details)
		var activity []session.ToolActivity
		for _, v := range final {
			task := session.ToolActivity{ID: v.ID, Model: v.Model, Turns: v.Turns, Usage: v.Usage}
			if v.At > 0 {
				task.At = time.UnixMilli(v.At).UTC()
			}
			activity = append(activity, task)
		}
		return activity
	}
}
