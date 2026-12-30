package tui

import (
	"time"

	"github.com/yaocccc/mogu/internal/tui/render"
)

// Update precedes View. On a changed snapshot allow one wake for a potential
// timer; subsequent clock-only frames use the actual visible row ranges.
func (m *Model) pluginTimerDelay(now time.Time) time.Duration {
	main := m.lay.pluginTimer
	if !m.lay.timersKnown {
		main = m.pluginTimerCandidate()
	}
	if main {
		return time.Second - time.Duration(now.Add(m.skew).Nanosecond())
	}
	return 0
}

func (m *Model) pluginTimerCandidate() bool {
	if m.width < 1 || m.height < 1 {
		return false
	}
	if _, full := m.sideWidth(m.width, m.height); full {
		return false
	}
	if s := m.summary; s != nil && !m.inspectorFullscreen() && render.PluginBlocksLive(s.popup.panel.summary) {
		return true
	}
	for _, p := range []*popup{m.top(), m.inspector.plugin} {
		if p != nil && p.panel != nil && render.PluginBlocksLive(p.panel.tabs[p.panel.group].Blocks) {
			return true
		}
	}
	return false
}
