package daemon

import "github.com/yaocccc/mogu/internal/daemon/driver"

// Load the immutable registry at run start, not when the writer opens.
// Capture the writer's native kind, never the actor's selected route.
func (b *pluginBridge) newToolUsage(kind string) func() driver.ToolUsageObserver {
	return func() driver.ToolUsageObserver {
		return newToolUsage(b.toolViews(), kind)
	}
}
