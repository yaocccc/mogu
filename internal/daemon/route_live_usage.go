package daemon

import "github.com/yaocccc/mogu/internal/daemon/driver"

// Load the immutable registry at run start, not when the writer opens.
// The factory only holds the plugin bridge, never the actor's state.
func (b *pluginBridge) newToolUsage() driver.ToolUsageObserver {
	return newToolUsage(b.toolViews())
}
