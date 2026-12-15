package tui

import (
	"strings"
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
	m.opts.Dashboard = config.DashboardLayout{{ID: "meter:build"}, {ID: "meter:planUsage"}}.Normalized()
	for i := 2; i < len(m.opts.Dashboard); i++ {
		m.opts.Dashboard[i].Hidden = true
	}
	plan := proto.PluginWidget{Kind: "meter", ID: "planUsage"}
	build := proto.PluginWidget{Kind: "meter", ID: "build"}
	reset := time.Now().Add(3 * time.Hour).UnixMilli()
	data := view.Dashboard{Revision: 1, PluginMeters: []view.PluginMeterCard{
		{ID: "build", Title: "Build", Meters: []view.PluginMeter{{Label: "Tests", Percent: 83}}},
		{ID: "planUsage", Title: "Plan usage", Meters: []view.PluginMeter{{Label: "Weekly", Percent: 41, ResetAt: reset}}},
	}}
	onDashboard(d, func() view.Dashboard { return data })
	syncDashboard(t, m)
	expectDashboardMode(t, d, true)
	mustContain(t, m, "Build", "83%", "Plan usage", "41%")

	require.That(t, len(m.pluginWidgets()) == 2)
	require.That(t, m.widgetVisible(plan) && m.widgetVisible(build))

	// Hiding planUsage leaves the other plugin, the order and the snapshot alone.
	require.NoError(t, m.togglePluginWidget(plan, nil))
	require.That(t, !m.widgetVisible(plan) && m.widgetVisible(build))
	mustContain(t, m, "Build", "83%")
	mustNotContain(t, m, "Plan usage", "41%")
	require.That(t, len(m.dash.data.PluginMeters) == 2 && m.opts.Dashboard[0].ID == "meter:build" && m.opts.Dashboard[1].ID == "meter:planUsage", m.dash.data.PluginMeters)
	// Only the hidden card has a countdown: no timer is scheduled for it.
	require.That(t, m.dashboardMeterTick() == nil, "hidden meter scheduled a timer")
	layout, _ := config.DashboardPrefs()
	require.That(t, !layout.Enabled("meter:planUsage") && layout.Enabled("meter:build"), layout)

	// The hidden record keeps the entry discoverable without current meters.
	drain(t, m, event(m, proto.EventDashboardChanged, view.Dashboard{Revision: 2}))
	require.That(t, len(m.pluginWidgetOptions(proto.PluginInfo{ID: plan.ID})) == 1 && len(m.pluginWidgets()) == 0)
	data.Revision = 3
	drain(t, m, event(m, proto.EventDashboardChanged, data))
	mustContain(t, m, "Build")
	mustNotContain(t, m, "Plan usage")

	// The other meter can be toggled independently from the Dashboard.
	m.opts.Dashboard[0].Hidden = true
	mustNotContain(t, m, "Build", "Plan usage")
	require.NoError(t, m.togglePluginWidget(plan, nil))
	mustContain(t, m, "Plan usage", "41%")
	mustNotContain(t, m, "Build")
	m.opts.Dashboard[0].Hidden = false
	mustContain(t, m, "Build", "Plan usage", "41%")
	require.That(t, m.dashboardMeterTick() != nil, "visible countdown has no timer")
	layout, _ = config.DashboardPrefs()
	require.That(t, layout.Enabled("meter:planUsage") && !layout.Enabled("meter:build"), layout)
	require.That(t, strings.Index(m.dash.doc.Text(), "Build") < strings.Index(m.dash.doc.Text(), "Plan usage"))
	noRequest(t, d)
}
