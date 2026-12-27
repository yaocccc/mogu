package daemon

import (
	"encoding/json"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/maputil"
)

// Load the immutable registry at run start, not when the writer opens.
// Capture the writer's native kind, never the actor's selected route.
func (b *pluginBridge) newToolUsage(kind string) func() driver.ToolUsageObserver {
	return func() driver.ToolUsageObserver {
		return newToolUsage(b.toolViews(), kind)
	}
}

// Each run holds its declarations until reset so reloads never mix
// different keys or counters.
type toolUsage struct {
	views *toolview.Registry
	kind  string
	live  map[toolUsageKey]toolview.Live
}

type toolUsageKey struct{ name, id string }

func newToolUsage(views *toolview.Registry, kind string) *toolUsage {
	return &toolUsage{views: views, kind: kind}
}

func (u *toolUsage) ApplyToolDetails(name, callID string, details json.RawMessage) {
	for _, v := range u.views.Usage(u.kind, name, callID, details) {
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
