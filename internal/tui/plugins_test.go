package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
	"github.com/yaocccc/mogu/internal/view"
)

func TestPluginSidebar(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d := wideFixture(t)
		m.opts.SidebarRight = right
		tab := focusLive(t, m, d, "working")
		tab.snapshot.Meta.Plan = []view.PlanStep{{Goal: "Keep plan", Status: "pending"}}
		enableTodos(m)
		_, base := sideLayout(m)
		cards := []view.PluginCard{
			{ID: "demo.one", Title: "\x1b]0;bad\a标题\nA", Text: "一\t二\x01\nline2\nline3\nline4"},
			{ID: "demo.two", Title: "Second", Text: "last line"},
		}
		info := proto.DaemonInfo{PluginSidebar: cards}
		m.setInfo(info)
		mustNotContain(t, m, "标题 A") // no pluginsV1
		info.Features, info.PlanPlacement = []string{proto.FeaturePlugins}, "sidebar"
		m.setInfo(info)
		_, l := sideLayout(m)
		require.That(t, l.PluginCount == 6 && m.lay.plan.active && m.lay.plan.h == 2 && l.UsageRow == base.UsageRow, l)
		mustContain(t, m, "标题 A", "一 二", "Keep plan", "Second")
		mustNotContain(t, m, "last line", "\x01")
		require.That(t, !strings.Contains(m.View().Content, "\x1b]0;bad"))
		x, _ := m.sideContent()
		require.That(t, m.sidebarClick(x, l.PluginStart) == nil && m.cur == tab && m.top() == nil)
		m.sidebarWheel(l.PluginStart, 5)
		_, moved := sideLayout(m)
		require.That(t, moved.PluginOffset == 1 && moved.HistoryOffset == l.HistoryOffset &&
			moved.OpenOffset == l.OpenOffset && tab.todoScroll == 0, moved)
		mustContain(t, m, "last line")
		m.sidebarWheel(l.PluginStart, -5)
		mustNotContain(t, m, "last line")

		drain(t, m, event(m, proto.EventPluginSidebarChanged, proto.PluginSidebar{Items: cards[1:]}))
		mustContain(t, m, "last line")
		mustNotContain(t, m, "标题 A")
		drain(t, m, event(m, proto.EventPluginSidebarChanged, proto.PluginSidebar{Items: []view.PluginCard{}}))
		_, cleared := sideLayout(m)
		require.That(t, cleared == base, cleared, base)
		noRequest(t, d)

		// A new connection starts from its own snapshot.
		m.setInfo(info)
		m.dropConnection()
		mustNotContain(t, m, "标题 A")
		drain(t, m, m.reconnect())
		mustNotContain(t, m, "标题 A")
	})
}

func TestPluginCommandFromDraft(t *testing.T) {
	m, d := modelFixture(t)
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PluginCommands: []string{
		"devFlow.review", "DevFlow.review", "bad.name\n/quit", strings.Repeat("a", 33) + ".x", "x." + strings.Repeat("b", 33),
	}})
	d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) {
		return proto.PluginRunResult{Notify: "\x1b]0;bad\aOK", Editor: "/quit\n\x1b[31mdraft\x1b[0m\x01"}, nil
	})
	typeText(t, m, "/plugin:")
	require.That(t, len(m.cur.comp.items) == 1 && m.cur.comp.items[0].label == "/plugin:devFlow.review", m.cur.comp.items)
	press(t, m, key(tea.KeyTab))
	typeText(t, m, "args here")
	press(t, m, key(tea.KeyEnter))
	f := req(t, d)
	var p proto.PluginRunParams
	require.NoError(t, json.Unmarshal(f.Params, &p))
	require.That(t, f.Method == proto.MethodPluginsRun && p.Name == "devFlow.review" && p.Args == "args here", f)
	require.That(t, m.toast.text == "OK" && m.cur.editor.Value() == "/quit\ndraft" && m.cur.session == "", m.toast, m.cur.editor.Value())
	noRequest(t, d)
}

func TestPluginShortNames(t *testing.T) {
	m, d := modelFixture(t)
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PluginCommands: []string{"work.待办", "work.Review-2"}})
	typeText(t, m, "/待")
	items := m.cur.comp.items
	require.That(t, len(items) == 1 && items[0].label == "/待办" && strings.Contains(items[0].detail, "work"), items)
	press(t, m, key(tea.KeyTab))
	typeText(t, m, "修文档")
	press(t, m, key(tea.KeyEnter))
	var p proto.PluginRunParams
	expect(t, d, proto.MethodPluginsRun, &p)
	require.That(t, p.Name == "work.待办" && p.Args == "修文档", p)
	typeText(t, m, "/work.待办")
	items = m.cur.comp.items
	require.That(t, len(items) == 1 && items[0].label == "/work.待办", items)
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodPluginsRun, &p)
	require.That(t, p.Name == "work.待办", p)
	typeText(t, m, "/Review-2")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodPluginsRun, &p)
	require.That(t, p.Name == "work.Review-2", p)
	// A full-width space from a CJK input method still separates arguments.
	m.cur.editor.SetValue("/待办\u3000修文档")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodPluginsRun, &p)
	require.That(t, p.Name == "work.待办" && p.Args == "修文档", p)
	_, ok := m.slash("/review-2 arg")
	require.That(t, !ok, "plugin command matching should be case sensitive")
	noRequest(t, d)
}

func TestPluginNameConflictsAndUnload(t *testing.T) {
	m, d := modelFixture(t)
	d.on(proto.MethodSessionCommands, func(proto.Frame) (any, *proto.Error) {
		return proto.CommandsResult{Commands: []proto.Command{{Name: "review", Source: "prompt"}}}, nil
	})
	tb := focusLive(t, m, d, "a")
	info := proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PluginCommands: []string{"code.review", "code.help"}}
	m.setInfo(info)
	items := m.slashItems(tb, "help")
	require.That(t, len(items) == 2 && items[0].label == "/help" && items[1].label == "/code.help", items)
	typeText(t, m, "/help")
	press(t, m, key(tea.KeyEnter))
	require.That(t, len(m.modals) > 0, "builtin /help must win")
	press(t, m, key(tea.KeyEscape))
	typeText(t, m, "/review")
	items = tb.comp.items
	require.That(t, len(items) == 1 && items[0].label == "/review" && strings.Contains(items[0].detail, "code"), items)
	press(t, m, key(tea.KeyEnter))
	var p proto.PluginRunParams
	expect(t, d, proto.MethodPluginsRun, &p)
	require.That(t, p.Name == "code.review", p)

	change := func(names ...string) {
		drain(t, m, event(m, proto.EventPluginCommandsChanged, proto.PluginCommands{Commands: names}))
	}
	typeText(t, m, "/review")
	change("code.review", "docs.review")
	items = tb.comp.items
	require.That(t, len(items) == 2 && items[0].label == "/code.review" && items[1].label == "/docs.review", items)
	press(t, m, key(tea.KeyEnter))
	require.That(t, tb.editor.Value() == "/review" && strings.Contains(m.toast.text, "/id.name"), tb.editor.Value(), m.toast)
	typeText(t, m, " private")
	press(t, m, key(tea.KeyEnter))
	require.That(t, tb.editor.Value() == "/review private", tb.editor.Value())
	noRequest(t, d)
	change("docs.review")
	press(t, m, key(tea.KeyEnter))
	expect(t, d, proto.MethodPluginsRun, &p)
	require.That(t, p.Name == "docs.review" && p.Args == "private", p)
	change()
	for _, input := range []string{"/review private", "/docs.review private", "/code.review private"} {
		tb.editor.SetValue(input)
		drain(t, m, m.send(false))
		require.That(t, tb.editor.Value() == input && m.toast.level == levelWarning, input)
	}
	noRequest(t, d)
	for _, next := range []proto.DaemonInfo{{Features: info.Features}, {PluginCommands: info.PluginCommands}} {
		m.setInfo(next)
		_, handled := m.slash("/review pi")
		require.That(t, !handled, "new connection must not reserve stale commands")
	}
}

func TestPluginCommandsRefreshAndNeverFallThrough(t *testing.T) {
	m, d := modelFixture(t)
	const prefix = "/plugin:"
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PluginCommands: []string{"example.one"}})
	typeText(t, m, prefix)
	drain(t, m, event(m, proto.EventPluginCommandsChanged, proto.PluginCommands{Commands: []string{"example.two"}}))
	require.That(t, len(m.cur.comp.items) == 1 && m.cur.comp.items[0].label == prefix+"example.two", m.cur.comp.items)
	drain(t, m, event(m, proto.EventPluginCommandsChanged, proto.PluginCommands{Commands: []string{}}))
	require.That(t, !m.cur.comp.visible(), m.cur.comp.items)
	for _, info := range []proto.DaemonInfo{m.info, {PluginCommands: []string{"example.two"}}} {
		m.setInfo(info)
		text := prefix + "example.two PRIVATE"
		m.cur.editor.SetValue(text)
		drain(t, m, m.send(true))
		require.That(t, m.cur.editor.Value() == text && m.toast.level == levelWarning && !strings.Contains(m.toast.text, "PRIVATE"), m.toast)
	}
	noRequest(t, d)
}

func TestPluginDelayedResultsAndReconnect(t *testing.T) {
	m, d := modelFixture(t)
	origin := focusLive(t, m, d, "a")
	info := proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PluginCommands: []string{"example.review"}}
	m.setInfo(info)
	d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) {
		return proto.PluginRunResult{Editor: "replacement", Notify: "done"}, nil
	})
	run := func() tea.Cmd {
		origin.editor.SetValue("/plugin:example.review")
		return m.send(false)
	}
	cmd := run()
	origin.editor.SetValue("new user input")
	drain(t, m, cmd)
	require.That(t, origin.editor.Value() == "new user input", origin.editor.Value())
	old := run()
	latest := run()
	drain(t, m, old)
	require.That(t, origin.editor.Value() == "", "superseded result")
	m.cur = m.addTab("/other")
	drain(t, m, latest)
	require.That(t, origin.editor.Value() == "replacement" && m.cur.editor.Value() == "" && m.toast.text != "done", "reply applied to wrong tab")
	m.cur = origin
	origin.editor.SetValue("/plugin:")
	m.updateCompletion(origin)
	require.That(t, origin.comp.visible(), "plugin completion missing")
	gen := m.generation
	m.dropConnection()
	require.That(t, !origin.comp.visible(), "stale completion on disconnect")
	m.update(wireMsg{gen: gen, Message: client.Message{Frame: proto.Frame{Event: proto.EventPluginCommandsChanged, Data: raw(proto.PluginCommands{Commands: []string{"stale.name"}})}}})
	require.That(t, len(m.info.PluginCommands) == 0, "old connection changed commands")
}

func TestPluginEditedThenCleared(t *testing.T) {
	m, d := modelFixture(t)
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PluginCommands: []string{"example.review"}})
	for _, failure := range []*proto.Error{nil, {Code: proto.CodeUnavailable}} {
		d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) {
			return proto.PluginRunResult{Editor: "replacement"}, failure
		})
		m.cur.editor.SetValue("/plugin:example.review secret")
		cmd := m.send(false)
		press(t, m, key('x'), key(tea.KeyBackspace))
		require.That(t, m.cur.editor.Value() == "", "expected cleared input")
		drain(t, m, cmd)
		require.That(t, m.cur.editor.Value() == "", "late plugin reply filled an edited draft")
	}
}

func TestPluginDisconnectRestoresOnlyUneditedCommand(t *testing.T) {
	m, d := modelFixture(t)
	info := m.info
	info.Features, info.PluginCommands = []string{proto.FeaturePlugins}, []string{"example.review"}
	m.setInfo(info)
	d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) {
		return proto.PluginRunResult{Editor: "old result"}, nil
	})
	const command = "/plugin:example.review private args"
	origin, gen := m.cur, m.generation
	for _, tab := range []*tab{origin, m.addTab("/other")} {
		m.cur = tab
		tab.editor.SetValue(command)
		require.That(t, m.send(false)() == nil, "plugin request failed")
		require.That(t, req(t, d).Method == proto.MethodPluginsRun, "expected plugin request")
	}
	late := <-m.conn.Events() // response queued, but not applied before connection loss
	m.cur.editor.SetValue("next draft")
	m.dropConnection()
	require.That(t, origin.editor.Value() == command && m.cur.editor.Value() == "next draft", "lost or misdirected command")
	require.That(t, m.toast.level == levelWarning && !strings.Contains(m.toast.text, "private"), m.toast)
	c, _, err := m.dial(t.Context())
	require.NoError(t, err)
	defer c.Close()
	drain(t, m, m.retried(retryMsg{gen: m.generation, c: c, info: info}))
	m.update(wireMsg{gen: gen, Message: late})
	require.That(t, origin.editor.Value() == command, "stale result or reconnect replaced the restored command")
	for len(d.requests) > 0 {
		switch f := req(t, d); f.Method {
		case proto.MethodPluginsRun, proto.MethodSessionNew, proto.MethodSessionPrompt, proto.MethodSessionSubmit:
			t.Fatal("replayed on reconnect", f.Method)
		}
	}
}

func expectDashboardMode(t *testing.T, d *fakeDaemon, passive bool) {
	t.Helper()
	var params proto.DashboardSubscribeParams
	expect(t, d, proto.MethodDashboardSubscribe, &params)
	require.Thatf(t, params.Passive == passive, "expected passive=%v, got %+v", passive, params)
}

func TestPluginCardsWithoutHistory(t *testing.T) {
	m, d := modelFixture(t)
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}})
	hideAllDashboardWidgets(m)
	cards := []view.PluginCard{{ID: "example.stats", Title: "\x1b]0;bad\aStats", Text: "**plain**\n\x1b[31msecond\x1b[0m\n\n" + strings.Repeat("👩‍💻", 20)}}
	onDashboard(d, func() view.Dashboard { return view.Dashboard{Revision: 1, Failed: true, PluginCards: cards} })
	syncDashboard(t, m)
	expectDashboardMode(t, d, true)
	mustContain(t, m, "Stats", "**plain**", "second")
	for w := 1; w <= 90; w++ {
		doc := m.dashboardDoc(m.cur, w, 25)
		for _, s := range doc.Rows {
			require.Thatf(t, ansi.StringWidth(s) <= w && !strings.Contains(s, "bad") && !strings.Contains(s, "\x1b[31m"), "width %d: %q", w, s)
		}
	}
	drain(t, m, event(m, proto.EventDashboardChanged, view.Dashboard{Revision: 2, Failed: true}))
	mustNotContain(t, m, "**plain**", "second")
}

func TestPluginDashboardMetersWithoutHistory(t *testing.T) {
	m, d := modelFixture(t)
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}})
	m.setLanguage(i18n.English)
	m.skew = 2 * time.Hour
	m.opts.Dashboard = config.DashboardLayout{{ID: "meter:build"}, {ID: "meter:other"}}.Normalized()
	for i := 2; i < len(m.opts.Dashboard); i++ {
		m.opts.Dashboard[i].Hidden = true
	}
	data := view.Dashboard{Revision: 1, PluginMeters: []view.PluginMeterCard{
		{ID: "build", Title: "Build", TitleZh: "构建", Meters: []view.PluginMeter{
			{Label: "Tests", Percent: 83, Tone: "danger", ResetAt: time.Now().Add(3 * time.Hour).UnixMilli()},
		}},
		{ID: "hidden", Title: "Empty meter"},
		{ID: "other", Title: "Storage", Meters: []view.PluginMeter{{Label: "Free", Percent: 0}}},
	}}
	onDashboard(d, func() view.Dashboard { return data })
	syncDashboard(t, m)
	expectDashboardMode(t, d, true)
	mustContain(t, m, "Build", "Tests", "83%", "1h", "Storage", "Free", "0%")
	mustNotContain(t, m, "Empty meter", "3h", "PLAN USAGE")
	require.That(t, m.dashboardMeterTick() != nil && m.dashboardMeterTick() == nil, "expected one pending countdown tick")
	m.update(dashboardMeterTick{m.generation})
	m.setLanguage(i18n.Chinese)
	mustContain(t, m, "构建", "Storage")
	mustNotContain(t, m, "Build")
	m.opts.Dashboard[0].Hidden = true
	mustNotContain(t, m, "构建", "83%")
	mustContain(t, m, "Storage")
	require.That(t, m.dashboardMeterTick() == nil, "hidden meter scheduled a timer")
	m.opts.Dashboard[0].Hidden = false
	drain(t, m, event(m, proto.EventDashboardChanged, view.Dashboard{
		Revision: 2, PluginMeters: []view.PluginMeterCard{{ID: "build", Title: "Build", Meters: []view.PluginMeter{{Label: "Tests", Percent: 97}}}},
	}))
	mustContain(t, m, "Build", "97%")
	mustNotContain(t, m, "Storage", "83%")
	drain(t, m, event(m, proto.EventDashboardChanged, view.Dashboard{Revision: 3}))
	mustNotContain(t, m, "Build", "97%")
	noRequest(t, d)
}

func TestPluginDashboardModeChanges(t *testing.T) {
	m, d := modelFixture(t)
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}})
	m.opts.Dashboard = config.DashboardLayout{{ID: "today"}}.Normalized()
	for i := range m.opts.Dashboard {
		m.opts.Dashboard[i].Hidden = i != 0
	}
	onDashboard(d, func() view.Dashboard { return dashboardFixture(1) })
	cmd := m.ensureDashboard()
	m.opts.Dashboard[0].Hidden = true
	require.That(t, m.ensureDashboard() == nil, "overlapping mode change")
	drain(t, m, cmd)
	expectDashboardMode(t, d, false)
	syncDashboard(t, m)
	expectDashboardMode(t, d, true)
	m.opts.Dashboard[0].Hidden = false
	syncDashboard(t, m)
	expectDashboardMode(t, d, false)
	m.cur.sending = true
	syncDashboard(t, m)
	expect(t, d, proto.MethodDashboardUnsubscribe, nil)
}

func TestPluginDashboardFallback(t *testing.T) {
	m, d := modelFixture(t)
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}})
	m.opts.Dashboard = config.DashboardLayout{{ID: "worktree", Hidden: true}, {ID: "meter:example", Hidden: true}}
	d.on(proto.MethodDashboardSubscribe, func(f proto.Frame) (any, *proto.Error) {
		var params proto.DashboardSubscribeParams
		if json.Unmarshal(f.Params, &params) != nil || !params.Passive {
			return nil, &proto.Error{Code: proto.CodeUnavailable, Message: "no_pi_history"}
		}
		return view.Dashboard{Revision: 1, Failed: true, PluginCards: []view.PluginCard{{ID: "example.stats", Title: "Stats", Text: "no history needed"}}}, nil
	})
	syncDashboard(t, m)
	expectDashboardMode(t, d, false)
	syncDashboard(t, m)
	expectDashboardMode(t, d, true)
	mustContain(t, m, "no history needed")
	syncDashboard(t, m)
	noRequest(t, d)
	m.cur.sending = true
	syncDashboard(t, m)
	expect(t, d, proto.MethodDashboardUnsubscribe, nil)
	d.on(proto.MethodDashboardSubscribe, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable}
	})
	m.cur.sending = false
	syncDashboard(t, m)
	expectDashboardMode(t, d, true)
	syncDashboard(t, m)
	noRequest(t, d)
	m.generation++
	syncDashboard(t, m)
	expectDashboardMode(t, d, false)
}

func TestReloadCommand(t *testing.T) {
	m, d := modelFixture(t)
	m.setLanguage(i18n.English)
	// Neither pluginsV1 nor a plugin is needed; a plugin's short name and
	// a Pi command of the same name never take /reload.
	m.setInfo(proto.DaemonInfo{PluginCommands: []string{"x.reload"}})
	m.setInfo(proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PluginCommands: []string{"x.reload"}})
	reply := func(r proto.ReloadResult, e *proto.Error) {
		d.on(proto.MethodDaemonReload, func(proto.Frame) (any, *proto.Error) {
			if e != nil {
				return nil, e
			}
			return r, nil
		})
	}
	run := func() {
		t.Helper()
		typeText(t, m, "/reload")
		press(t, m, key(tea.KeyEnter))
		f := req(t, d)
		require.That(t, f.Method == proto.MethodDaemonReload && (len(f.Params) == 0 || string(f.Params) == "null" || string(f.Params) == "{}"), f)
	}
	typeText(t, m, "/relo")
	items := m.cur.comp.items
	require.That(t, len(items) == 2 && items[0].label == "/reload" && items[1].label == "/x.reload", items)
	press(t, m, key(tea.KeyEscape))
	m.cur.editor.SetValue("")

	reply(proto.ReloadResult{Plugins: []string{"a", "b"}, Errors: []string{}}, nil)
	run()
	require.That(t, m.toast.level == levelInfo && strings.Contains(m.toast.text, "2 active"), m.toast)
	require.That(t, m.cur.session == "" && m.cur.editor.Value() == "", m.cur.session, m.cur.editor.Value())

	reply(proto.ReloadResult{Plugins: []string{"a"}, Errors: []string{"plugin b: setup failed\x1b[31m\nnext"}}, nil)
	run()
	require.That(t, m.toast.level == levelWarning && strings.Contains(m.toast.text, "plugin b: setup failed") &&
		!strings.ContainsAny(m.toast.text, "\x1b\n"), m.toast)

	for _, c := range []struct {
		e     *proto.Error
		level string
		want  string
	}{
		{&proto.Error{Code: proto.CodeBusy, Message: "busy"}, levelWarning, "already running"},
		{&proto.Error{Code: proto.CodeUnknownMethod, Message: "unknown method"}, levelWarning, "SIGHUP"},
		{&proto.Error{Code: proto.CodeBackend, Message: "invalid mogud.json\x07"}, levelError, "nothing changed: invalid mogud.json"},
	} {
		reply(proto.ReloadResult{}, c.e)
		run()
		require.That(t, m.toast.level == c.level && strings.Contains(m.toast.text, c.want) && !strings.Contains(m.toast.text, "\x07"), m.toast)
	}

	// Arguments are rejected locally; draft text typed later is untouched.
	typeText(t, m, "/reload now")
	press(t, m, key(tea.KeyEnter))
	require.That(t, m.toast.level == levelWarning && strings.Contains(m.toast.text, "Usage"), m.toast)
	noRequest(t, d)
}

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
	layout, _ := config.ReadPreferences().DashboardPrefs()
	require.That(t, !layout.Enabled(home) && layout.Enabled("today") && layout[len(layout)-1].ID == home, layout)
	drain(t, m, m.switchSettings(p, "dashboard"))
	p.selectValue(home)
	require.That(t, p.selected == moved && p.options[p.selected].label == "[ ] Todo", p.options)
	press(t, m, key(' '), key('s', tea.ModCtrl))
	layout, _ = config.ReadPreferences().DashboardPrefs()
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
	hideAllDashboardWidgets(m)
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
	m.opts.Dashboard, _ = config.ReadPreferences().DashboardPrefs()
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
