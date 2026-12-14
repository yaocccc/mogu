package tui

import (
	"slices"

	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

// Per-plugin Dashboard meter preferences. The "plugin-meters" layout widget
// stays the global switch; these only hide individual plugins' cards on this
// client and never change subscriptions, the sidebar or other plugins.

// The local Dashboard control stays available even on older daemons
// that cannot report a plugin catalog or a meter card.
const planUsagePluginID = "planUsage"

// hasPluginMeters reports whether id has (or may have) Dashboard meters.
func (m *Model) hasPluginMeters(id string) bool {
	if id == planUsagePluginID || slices.Contains(m.opts.HiddenPluginMeters, id) {
		return true
	}
	if d := m.dash.data; d != nil {
		for _, card := range d.PluginMeters {
			if card.ID == id {
				return true
			}
		}
	}
	return false
}

// pluginMetersVisible is the per-plugin preference alone, independent of
// the global Dashboard widget.
func (m *Model) pluginMetersVisible(id string) bool {
	return !slices.Contains(m.opts.HiddenPluginMeters, id)
}

// togglePluginMeters flips and saves id's preference. The in-memory state
// changes only after a successful save.
func (m *Model) togglePluginMeters(id string) error {
	hidden := slices.Clone(m.opts.HiddenPluginMeters)
	if i := slices.Index(hidden, id); i >= 0 {
		hidden = slices.Delete(hidden, i, i+1)
	} else {
		hidden = append(hidden, id)
	}
	if err := config.SaveHiddenPluginMeters(hidden); err != nil {
		return err
	}
	m.opts.HiddenPluginMeters = hidden
	return nil
}

// visiblePluginMeters returns a fresh slice without hidden plugins; the
// shared snapshot is never modified.
func (m *Model) visiblePluginMeters(cards []view.PluginMeterCard) []view.PluginMeterCard {
	var out []view.PluginMeterCard
	for _, card := range cards {
		if m.pluginMetersVisible(card.ID) {
			out = append(out, card)
		}
	}
	return out
}
