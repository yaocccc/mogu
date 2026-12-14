package tui

import (
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPluginMetersHiddenPerPlugin(t *testing.T) {
	m, d := modelFixture(t)
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}})
	m.setLanguage(i18n.English)
	m.opts.Dashboard = config.DashboardLayout{{ID: "plugin-meters"}}.Normalized()
	for i := 1; i < len(m.opts.Dashboard); i++ {
		m.opts.Dashboard[i].Hidden = true
	}
	layout := slices.Clone(m.opts.Dashboard)
	reset := time.Now().Add(3 * time.Hour).UnixMilli()
	data := view.Dashboard{Revision: 1, PluginMeters: []view.PluginMeterCard{
		{ID: "build", Title: "Build", Meters: []view.PluginMeter{{Label: "Tests", Percent: 83}}},
		{ID: "planUsage", Title: "Plan usage", Meters: []view.PluginMeter{{Label: "Weekly", Percent: 41, ResetAt: reset}}},
	}}
	onDashboard(d, func() view.Dashboard { return data })
	syncDashboard(t, m)
	expectDashboardMode(t, d, true)
	mustContain(t, m, "Build", "83%", "Plan usage", "41%")

	require.That(t, m.hasPluginMeters("planUsage") && m.hasPluginMeters("build") && !m.hasPluginMeters("pin"))
	require.That(t, m.pluginMetersVisible("planUsage") && m.pluginMetersVisible("build"))

	// Hiding planUsage leaves the other plugin, the layout and the snapshot alone.
	require.NoError(t, m.togglePluginMeters("planUsage"))
	require.That(t, !m.pluginMetersVisible("planUsage") && m.pluginMetersVisible("build"))
	mustContain(t, m, "Build", "83%")
	mustNotContain(t, m, "Plan usage", "41%")
	require.That(t, len(m.dash.data.PluginMeters) == 2 && slices.Equal(m.opts.Dashboard, layout), m.dash.data.PluginMeters)
	// Only the hidden card has a countdown: no timer is scheduled for it.
	require.That(t, m.dashboardMeterTick() == nil, "hidden meter scheduled a timer")
	ids, err := config.ReadPreferences().HiddenPluginMeters()
	require.That(t, err == nil && slices.Equal(ids, []string{"planUsage"}), ids, err)

	// The hidden record keeps the entry discoverable without current meters.
	drain(t, m, event(m, proto.EventDashboardChanged, view.Dashboard{Revision: 2}))
	require.That(t, m.hasPluginMeters("planUsage") && !m.hasPluginMeters("build"))
	data.Revision = 3
	drain(t, m, event(m, proto.EventDashboardChanged, data))
	mustContain(t, m, "Build")
	mustNotContain(t, m, "Plan usage")

	// The global widget still hides every plugin regardless of the preference.
	m.opts.Dashboard[0].Hidden = true
	mustNotContain(t, m, "Build", "Plan usage")
	m.opts.Dashboard[0].Hidden = false

	require.NoError(t, m.togglePluginMeters("planUsage"))
	mustContain(t, m, "Build", "Plan usage", "41%")
	require.That(t, m.dashboardMeterTick() != nil, "visible countdown has no timer")
	ids, _ = config.ReadPreferences().HiddenPluginMeters()
	require.That(t, len(ids) == 0, ids)
	noRequest(t, d)
}
