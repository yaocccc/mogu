package tui

import (
	"slices"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Update precedes View. On a changed snapshot allow one wake for a potential
// timer; subsequent clock-only frames use the actual visible row ranges.
func (m *Model) pluginTimerDelay(now time.Time) time.Duration {
	main, side := m.lay.pluginTimer, m.lay.sideTimer
	if !m.lay.timersKnown {
		main, side = m.pluginTimerCandidates()
	}
	next := func(skew time.Duration) time.Duration {
		return time.Second - time.Duration(now.Add(skew).Nanosecond())
	}
	if side {
		delay := next(m.sidebarScope().skew)
		if main {
			return min(delay, next(m.skew))
		}
		return delay
	}
	if main {
		return next(m.skew)
	}
	return 0
}

func (m *Model) pluginTimerCandidates() (main, side bool) {
	if m.width < 1 || m.height < 1 || m.terminalPaneVisible() {
		return false, false
	}
	w, full := m.sideWidth(m.width, m.height)
	if w > 0 {
		ws := m.sidebarScope()
		if m.pluginConnection(true) != nil && slices.Contains(ws.info.Features, proto.FeaturePlugins) && slices.Contains(ws.info.Features, proto.FeaturePluginBlocks) {
			side = slices.ContainsFunc(m.visibleSidebarCards(ws.info.PluginSidebar), func(c view.PluginCard) bool {
				return render.PluginBlocksLive(c.Blocks)
			})
		}
	}
	if full {
		return false, side
	}
	for _, p := range []*popup{m.top(), m.inspector.plugin} {
		if p != nil && p.panel != nil && render.PluginBlocksLive(p.panel.tabs[p.panel.group].Blocks) {
			return true, side
		}
	}
	if d := m.dash.data; d != nil && !m.inspectorFullscreen() && m.dashboardVisible() && slices.Contains(m.info.Features, proto.FeaturePluginBlocks) {
		main = slices.ContainsFunc(m.dashboardCards(d.PluginCards), func(c view.PluginCard) bool {
			return m.opts.Dashboard.Enabled(config.CardPrefix+c.ID) && render.PluginBlocksLive(c.Blocks)
		})
	}
	return main, side
}
