package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPluginWidgetSettingsInEmptyTodoAndLayoutDraft(t *testing.T) {
	m, d := wideFixture(t)
	const home, side = "card:todo.tasks", "sidebar:todo.tasks"
	widgets := []proto.PluginWidget{
		{Kind: "card", ID: "todo.tasks", Title: "Todo"},
		{Kind: "sidebar", ID: "todo.tasks", Title: "Todo"},
	}
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins, proto.FeaturePluginSettings}, PluginWidgets: widgets})
	d.on(proto.MethodPluginsList, func(proto.Frame) (any, *proto.Error) {
		return proto.PluginList{Plugins: []proto.PluginInfo{{ID: "todo", Active: true, Enabled: true, Available: true}}}, nil
	})
	p := enterDashboardPage(t, m)
	p.selectValue(home)
	require.That(t, p.options[p.selected].label == "[✓] Todo", p.options)
	press(t, m, key('['), key('['))
	moved := p.selected
	p.selectValue("today")
	press(t, m, key(' '))
	drain(t, m, m.switchSettings(p, "plugins"))
	expect(t, d, proto.MethodPluginsList, nil)
	// Both controls are available before the first sidebar or Dashboard snapshot.
	_, hit := m.renderPopup(p, 100, 24)
	require.That(t, len(hit.pluginRows) == 3 && hit.pluginRows[1].value == home && hit.pluginRows[2].value == side, hit.pluginRows)
	drain(t, m, m.popupClick(p, hit, hit.previewLeft+1, hit.optionY+2))
	hidden, err := config.ReadPreferences().HiddenPluginSidebar()
	require.That(t, err == nil && slices.Equal(hidden, []string{"todo.tasks"}) && m.opts.Dashboard.Enabled(home), hidden, err)
	press(t, m, key(tea.KeyEnter), key(tea.KeyDown))
	mustContain(t, m, "仅本机 TUI", "首页", "侧栏")
	press(t, m, key(tea.KeyEnter))
	layout, _ := config.DashboardPrefs()
	require.That(t, !layout.Enabled(home) && layout.Enabled("today") && layout[len(layout)-1].ID == home, layout)
	drain(t, m, m.switchSettings(p, "dashboard"))
	p.selectValue(home)
	require.That(t, p.selected == moved && p.options[p.selected].label == "[ ] Todo", p.options)
	press(t, m, key(' '), key('s', tea.ModCtrl))
	layout, _ = config.DashboardPrefs()
	require.That(t, layout.Enabled(home) && !layout.Enabled("today") && layout[moved].ID == home, layout)
	drain(t, m, m.switchSettings(p, "plugins"))
	expect(t, d, proto.MethodPluginsList, nil)
	press(t, m, key(tea.KeyEnter))
	require.That(t, p.options[1].detail == "显示" && p.options[2].detail == "隐藏", p.options)
	press(t, m, key(tea.KeyEscape), key(tea.KeyEscape))
	drain(t, m, event(m, proto.EventPluginSidebarChanged, proto.PluginSidebar{Items: []view.PluginCard{
		{ID: "todo.tasks", Title: "Todo", Text: "hidden text"}, {ID: "other.info", Title: "Other", Text: "shown text"},
	}}))
	mustContain(t, m, "shown text")
	mustNotContain(t, m, "hidden text")
	require.That(t, len(m.info.PluginSidebar) == 2)
	noQueuedRequest(t, d)
}

func TestPluginWidgetsIndependentOrderReloadAndHiddenHits(t *testing.T) {
	m, d := wideFixture(t)
	widgets := []proto.PluginWidget{
		{Kind: "card", ID: "todo.tasks", Title: "Todo"},
		{Kind: "card", ID: "todo.stats", Title: "Stats"},
		{Kind: "meter", ID: "todo", Title: "Usage", TitleZh: "进度"},
		{Kind: "meter", ID: "other", Title: "Capacity"},
		{Kind: "sidebar", ID: "todo.tasks", Title: "Todo"},
	}
	side := actionCard("s", 1)
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins, proto.FeaturePluginActions}, PluginWidgets: widgets, PluginSidebar: []view.PluginCard{side}})
	m.opts.Dashboard = config.DashboardLayout(nil).Normalized()
	for i := range m.opts.Dashboard {
		m.opts.Dashboard[i].Hidden = true
	}
	m.dash.data = &view.Dashboard{
		PluginCards: []view.PluginCard{actionCard("d", 1), {ID: "todo.stats", Title: "Stats", Text: "One"}},
		PluginMeters: []view.PluginMeterCard{
			{ID: "todo", Title: "Usage", TitleZh: "进度", Meters: []view.PluginMeter{{Label: "Tasks", Percent: 55}}},
			{ID: "other", Title: "Capacity", Meters: []view.PluginMeter{{Label: "Other", Percent: 11}}},
		},
	}
	o := m.pluginWidgetOptions(proto.PluginInfo{ID: "todo", Active: true})
	require.That(t, len(o) == 4 && strings.Contains(o[0].label, "Todo") && strings.Contains(o[1].label, "Stats"), o)
	p := enterDashboardPage(t, m)
	require.That(t, len(p.options) == 8+4+3, p.options)
	for _, opt := range p.options {
		require.That(t, opt.value != "plugin-meters" && !strings.Contains(opt.label, "插件仪表"), opt)
	}
	p.selectValue("meter:other")
	press(t, m, key(' '))
	p.selectValue("card:todo.stats")
	press(t, m, key('['), key('['), key('['), key('['), key('s', tea.ModCtrl))
	assertOrder := func() {
		t.Helper()
		doc := ansi.Strip(m.dashboardDoc(m.cur, 50, 36).Text())
		a, b, c := strings.Index(doc, "Stats"), strings.Index(doc, "进度"), strings.Index(doc, "Todo")
		require.That(t, a >= 0 && a < b && b < c && !strings.Contains(doc, "Capacity"), doc)
	}
	assertOrder()
	drain(t, m, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Widgets: []proto.PluginWidget{}}))
	require.That(t, len(p.options) == 8+3 && p.selected < len(p.options), p.options)
	require.That(t, !strings.Contains(ansi.Strip(m.dashboardDoc(m.cur, 50, 36).Text()), "Stats"))
	press(t, m, key('s', tea.ModCtrl))
	widgets[1].Title = "\x1b[31mRenamed\x1b[0m"
	drain(t, m, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Widgets: widgets}))
	p.selectValue("card:todo.stats")
	require.That(t, p.options[p.selected].label == "[✓] Renamed", p.options)
	press(t, m, key(tea.KeyEscape))
	m.opts.Dashboard, _ = config.DashboardPrefs()
	assertOrder()
	left, right := drawnAction(t, m, "s1"), drawnAction(t, m, "d1")
	require.NoError(t, m.togglePluginWidget(widgets[4], nil))
	require.That(t, m.clickPluginButton(left) == nil && m.clickPluginButton(right) != nil)
	delete(m.pluginActions, right.ActionID) // do not run the returned command
	require.NoError(t, m.togglePluginWidget(widgets[0], nil))
	require.That(t, m.clickPluginButton(right) == nil)
	mustNotContain(t, m, "[Done]")
	require.That(t, len(m.lay.pluginButtons) == 0 && len(m.dash.data.PluginCards) == 2)
	noQueuedRequest(t, d)
}

func TestPluginWidgetSaveFailurePreservesVisibility(t *testing.T) {
	m, _ := wideFixture(t)
	path := filepath.Join(os.Getenv(proto.EnvStateDir), "tui.json")
	require.NoError(t, os.WriteFile(path, []byte("broken"), 0600))
	for _, kind := range []string{"card", "sidebar"} {
		w := proto.PluginWidget{Kind: kind, ID: "todo.tasks"}
		require.That(t, m.togglePluginWidget(w, nil) != nil && m.widgetVisible(w))
	}
}

func TestDashboardWidgetDuplicateTitlesAndUnknownKinds(t *testing.T) {
	m, _ := wideFixture(t)
	m.setInfo(proto.DaemonInfo{PluginWidgets: []proto.PluginWidget{
		{Kind: "meter", ID: "build", Title: "Progress", TitleZh: "进度"},
		{Kind: "meter", ID: "storage", Title: "Capacity", TitleZh: "进度"},
		{Kind: "card", ID: "build.stats", Title: "进度"},
		{Kind: "card", ID: "build.today", Title: "今日"},
		{Kind: "card", ID: "invalid", Title: "Invalid"},
		{Kind: "future", ID: "build", Title: "Unknown"},
		{Kind: "meter", ID: "storage", Title: "Duplicate"},
	}})
	p := enterDashboardPage(t, m)
	require.That(t, len(p.options) == 8+4+3)
	for id, title := range map[string]string{"meter:build": "build · 进度", "meter:storage": "storage · 进度", "card:build.today": "build.today · 今日", "card:build.stats": "build.stats · 进度"} {
		p.selectValue(id)
		require.That(t, p.options[p.selected].label == "[✓] "+title, p.options)
	}
	options := m.pluginWidgetOptions(proto.PluginInfo{ID: "build", Active: true})
	require.That(t, len(options) == 3 && options[0].label == "首页 · build · 进度" && options[1].label == "首页 · build.stats · 进度", options)
}
