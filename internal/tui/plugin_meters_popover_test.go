package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func meterDashboard(t *testing.T, right bool) *Model {
	t.Helper()
	m, _ := wideFixture(t)
	m.opts.SidebarRight = right
	m.opts.Dashboard = config.DashboardLayout{{ID: "meter:build"}, {ID: "meter:batch"}}.Normalized()
	for i := 2; i < len(m.opts.Dashboard); i++ {
		m.opts.Dashboard[i].Hidden = true
	}
	m.setInfo(proto.DaemonInfo{PluginWidgets: []proto.PluginWidget{
		{Kind: "meter", ID: "build", Title: "Build"},
		{Kind: "meter", ID: "batch", Title: "Queue"},
	}})
	m.dash.data = &view.Dashboard{PluginMeters: []view.PluginMeterCard{
		{ID: "build", Title: "Build", Variant: "compact", Popover: "hover",
			Meters:  []view.PluginMeter{{Label: "Tests", Percent: 83}, {Label: "Lint", Percent: 77}},
			Details: []view.PluginFooterDetail{{Label: "Runner", Value: "online", ResetAt: time.Now().Add(time.Hour).UnixMilli()}}},
		{ID: "batch", Title: "Queue", Popover: "click", Meters: []view.PluginMeter{{Label: "Jobs", Percent: 41}},
			Details: []view.PluginFooterDetail{{Label: "Waiting", Value: "five"}}},
	}}
	return m
}

func TestDashboardMeterPopover(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m := meterDashboard(t, right)
		// Resolve the trigger from painted cells, independently of the hit geometry.
		x, y := cellOf(t, m, "Tests")
		x2, y2 := cellOf(t, m, "Jobs")
		line := strings.Split(screen(m), "\n")[y]
		require.That(t, !strings.Contains(ansi.Cut(line, x, x2), "━") && strings.Contains(ansi.TruncateLeft(line, x2, ""), "━"), line)
		mustNotContain(t, m, "Runner", "Waiting")
		m.update(tea.MouseMotionMsg{X: x, Y: y})
		stale := usageHoverMsg{m.usageHover.seq}
		mustNotContain(t, m, "Runner")
		m.update(tea.MouseMotionMsg{X: x2, Y: y2})
		m.update(stale)
		m.update(usageHoverMsg{m.usageHover.seq})
		mustNotContain(t, m, "Runner", "Waiting")
		clickAt(t, m, x2, y2)
		mustContain(t, m, "Waiting", "five")
		clickAt(t, m, x2, y2)
		mustNotContain(t, m, "Waiting")

		m.update(tea.MouseMotionMsg{X: x, Y: y})
		m.update(usageHoverMsg{m.usageHover.seq})
		s := screen(m)
		require.That(t, strings.Count(s, "Tests") == 2 && strings.Count(s, "Lint") == 2 && strings.Contains(s, "Runner") && !strings.Contains(s, "Waiting"), s)
		require.That(t, m.dashboardMeterTick() != nil, "detail countdown did not schedule a wakeup")
		clickAt(t, m, x, y)
		m.update(tea.MouseMotionMsg{X: x2, Y: y2})
		mustContain(t, m, "Runner")
		press(t, m, key(tea.KeyEscape))
		mustNotContain(t, m, "Runner")
		clickAt(t, m, x, y)
		mustContain(t, m, "Runner")
		drain(t, m, m.openHelp())
		mustNotContain(t, m, "Runner")
		m.modals = nil
		mustNotContain(t, m, "Runner")

		m.update(tea.MouseMotionMsg{X: x, Y: y})
		stale = usageHoverMsg{m.usageHover.seq}
		m.dash.data = &view.Dashboard{PluginMeters: m.dash.data.PluginMeters[1:]}
		m.update(stale)
		mustNotContain(t, m, "Runner", "Waiting")
		require.That(t, !m.usageHover.on, "stale timer survived card replacement")
	})
}

func TestDashboardMeterSwitchAndDefaults(t *testing.T) {
	m := meterDashboard(t, true)
	x, y := cellOf(t, m, "Jobs")
	clickAt(t, m, x, y)
	mustContain(t, m, "Waiting")
	previous := m.cur
	m.cur = m.addTab(m.opts.Cwd)
	mustNotContain(t, m, "Waiting")
	m.cur = previous
	mustNotContain(t, m, "Waiting")
	c := &m.dash.data.PluginMeters[1]
	c.Variant, c.Popover = "", ""
	before := screen(m)
	c.Variant, c.Popover = "bars", "none"
	require.That(t, screen(m) == before)
	m.update(tea.MouseMotionMsg{X: x, Y: y})
	clickAt(t, m, x, y)
	require.That(t, !m.usageHover.on, "none accepted a click")
	mustNotContain(t, m, "Waiting")
}

func TestDashboardMeterScrollAndOcclusion(t *testing.T) {
	m := meterDashboard(t, false)
	m.update(tea.WindowSizeMsg{Width: 52, Height: 22}) // one column and no sidebar
	cards := m.dash.data.PluginMeters
	cards[0].Popover = ""
	for range 15 {
		cards[0].Meters = append(cards[0].Meters, view.PluginMeter{Label: "Extra", Percent: 55})
	}
	for i := range 30 {
		cards[1].Details = append(cards[1].Details, view.PluginFooterDetail{Label: fmt.Sprintf("Task%02d", i), Value: "pending"})
	}
	x, y := cellOf(t, m, "Tests")
	clickAt(t, m, x, y)
	mustNotContain(t, m, "Runner")
	m.cur.dashOffset = 1000
	x, y = cellOf(t, m, "Jobs")
	offset := m.cur.dashOffset
	require.That(t, offset > 0 && m.lay.sideW == 0)
	for _, mask := range []*popupGeom{&m.lay.toast, &m.lay.activityTip} {
		*mask = popupGeom{x: x - m.lay.mainX, y: y, w: 1, h: 1, active: true}
		m.click(tea.Mouse{X: x, Y: y, Button: tea.MouseLeft})
		require.That(t, !m.usageHover.on, "covered meter accepted a click")
		*mask = popupGeom{}
	}
	clickAt(t, m, x, y)
	mustContain(t, m, "Waiting", "↕ 1-")
	box := m.usageHover.box
	clickAt(t, m, box.x+1, box.y+1)
	for range 40 {
		m.update(tea.MouseWheelMsg{X: box.x + 1, Y: box.y + 1, Button: tea.MouseWheelDown})
	}
	mustContain(t, m, "Task29")
	require.That(t, m.cur.dashOffset == offset, "wheel scrolled the dashboard under the detail")
	m.update(tea.MouseWheelMsg{X: 0, Y: 1, Button: tea.MouseWheelUp})
	mustNotContain(t, m, "Task29")
	require.That(t, m.cur.dashOffset < offset && !m.usageHover.on)
	for _, size := range [][2]int{{40, 10}, {8, 18}, {4, 10}} {
		w, h := size[0], size[1]
		m.cur.dashOffset = 1000
		checkGeometry(t, m, w, h)
		r := m.dash.doc.Meters[0]
		clickAt(t, m, m.lay.mainX+r.X, max(0, r.Y-m.cur.dashOffset))
		s := screen(m)
		if w < 5 || m.lay.bodyHeight < 6 {
			require.That(t, !m.usageHover.on, "invisible popup still consumes input")
		}
		for _, row := range strings.Split(s, "\n") {
			require.That(t, ansi.StringWidth(row) <= w, row)
		}
	}
}

func TestPluginMetersHiddenPerPlugin(t *testing.T) {
	m, d := modelFixture(t)
	m.setLanguage(i18n.English)
	m.opts.Dashboard = config.DashboardLayout{{ID: "meter:build"}, {ID: "meter:deploy"}}.Normalized()
	for i := 2; i < len(m.opts.Dashboard); i++ {
		m.opts.Dashboard[i].Hidden = true
	}
	deploy := proto.PluginWidget{Kind: "meter", ID: "deploy", Title: "Deploy"}
	build := proto.PluginWidget{Kind: "meter", ID: "build", Title: "Build"}
	m.setInfo(proto.DaemonInfo{PluginWidgets: []proto.PluginWidget{build, deploy}})
	reset := time.Now().Add(3 * time.Hour).UnixMilli()
	data := view.Dashboard{Revision: 1, PluginMeters: []view.PluginMeterCard{
		{ID: "build", Title: "Build", Meters: []view.PluginMeter{{Label: "Tests", Percent: 83}}},
		{ID: "deploy", Title: "Deploy", Meters: []view.PluginMeter{{Label: "Weekly", Percent: 41, ResetAt: reset}}},
	}}
	onDashboard(d, func() view.Dashboard { return data })
	syncDashboard(t, m)
	expectDashboardMode(t, d, true)
	mustContain(t, m, "Build", "83%", "Deploy", "41%")

	require.That(t, len(m.pluginWidgets()) == 2)
	require.That(t, m.widgetVisible(deploy) && m.widgetVisible(build))

	// Hiding deploy leaves the other plugin, the order and the snapshot alone.
	require.NoError(t, m.togglePluginWidget(deploy, nil))
	require.That(t, !m.widgetVisible(deploy) && m.widgetVisible(build))
	mustContain(t, m, "Build", "83%")
	mustNotContain(t, m, "Deploy", "41%")
	require.That(t, len(m.dash.data.PluginMeters) == 2 && m.opts.Dashboard[0].ID == "meter:build" && m.opts.Dashboard[1].ID == "meter:deploy", m.dash.data.PluginMeters)
	// Only the hidden card has a countdown: no timer is scheduled for it.
	require.That(t, m.dashboardMeterTick() == nil, "hidden meter scheduled a timer")
	layout, _ := config.ReadPreferences().DashboardPrefs()
	require.That(t, !layout.Enabled("meter:deploy") && layout.Enabled("meter:build"), layout)

	// The registration keeps the entry discoverable without current meters.
	drain(t, m, event(m, proto.EventDashboardChanged, view.Dashboard{Revision: 2}))
	require.That(t, len(m.pluginWidgetOptions(proto.PluginInfo{ID: deploy.ID})) == 1 && len(m.pluginWidgets()) == 2)
	data.Revision = 3
	drain(t, m, event(m, proto.EventDashboardChanged, data))
	mustContain(t, m, "Build")
	mustNotContain(t, m, "Deploy")

	// The other meter can be toggled independently from the Dashboard.
	m.opts.Dashboard[0].Hidden = true
	mustNotContain(t, m, "Build", "Deploy")
	require.NoError(t, m.togglePluginWidget(deploy, nil))
	mustContain(t, m, "Deploy", "41%")
	mustNotContain(t, m, "Build")
	m.opts.Dashboard[0].Hidden = false
	mustContain(t, m, "Build", "Deploy", "41%")
	require.That(t, m.dashboardMeterTick() != nil, "visible countdown has no timer")
	layout, _ = config.ReadPreferences().DashboardPrefs()
	require.That(t, layout.Enabled("meter:deploy") && !layout.Enabled("meter:build"), layout)
	require.That(t, strings.Index(m.dash.doc.Text(), "Build") < strings.Index(m.dash.doc.Text(), "Deploy"))
	noRequest(t, d)
}
