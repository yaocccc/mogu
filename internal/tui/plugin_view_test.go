package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func viewInfo() proto.DaemonInfo {
	return proto.DaemonInfo{
		PluginWidgets:  []proto.PluginWidget{{Kind: "card", ID: "todo.tasks", Title: "Todo"}},
		PluginCommands: []string{"other.stats"},
		PluginBindings: map[string]proto.PluginBinding{"header.ctx_stat": {Command: "other.stats", ID: "generation/18"}},
	}
}

// Consume exactly one frame, including checking that no subscription or
// other operation preceded the explicit one-shot request.
func viewRequest(t *testing.T, d *fakeDaemon, method string, params any) proto.Frame {
	t.Helper()
	f := req(t, d)
	require.That(t, f.Method == method, f.Method)
	if method == proto.MethodPluginsRun || method == proto.MethodPluginsAct {
		fields, err := decode[map[string]json.RawMessage](f.Params)
		require.NoError(t, err)
		_, sent := fields["blocks"]
		require.That(t, !sent, method, string(f.Params))
	}
	if params != nil {
		require.NoError(t, json.Unmarshal(f.Params, params))
	}
	noQueuedRequest(t, d)
	return f
}

func clickStat(t *testing.T, m *Model, label string) tea.Cmd {
	t.Helper()
	header := rowsOf(m)[0]
	before, _, ok := strings.Cut(header, label)
	require.Thatf(t, ok, "missing stat %q: %s", label, header)
	x := ansi.StringWidth(before)
	require.That(t, m.pointerShapeAt(x, 0) == pointerHand, "context stat isn't clickable", header)
	return m.update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: 0})
}

func viewReply(container string) proto.PluginRunResult {
	row := reportRow("See more", "118", []view.DisplayBlock{
		{Kind: "table", Table: [][]string{{"Lookup", "Data"}, {"code", "abc"}}},
	})
	row.Key = "x"
	row.Hint = []view.PluginSpan{{Text: "lookup"}}
	tabs := []view.DisplayTab{
		{Key: "summary", Title: "Usage", Blocks: []view.DisplayBlock{
			{Kind: "field", Label: "Budget", Text: "42"},
			{Kind: "button", Action: &view.DisplayAction{ID: "forged", Label: "Not published"}},
		}},
		{Key: "more", Title: "Records", Blocks: []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{row}}}},
	}
	return proto.PluginRunResult{Open: &view.PluginView{Container: container, Title: "Native report",
		Blocks: []view.DisplayBlock{{Kind: "tabs", Tabs: tabs}},
	}}
}

func viewCell(t *testing.T, m *Model, label string) (int, int) {
	t.Helper()
	for y, row := range rowsOf(m) {
		if before, _, ok := strings.Cut(row, label); ok {
			return ansi.StringWidth(before), y
		}
	}
	t.Fatalf("no cell for %q: %s", label, screen(m))
	return 0, 0
}

func TestPluginViewSectionsAndSelection(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	m.setLanguage("en")
	m.cur.editor.SetValue("untouched")
	report := viewReply("inspector").Open
	report.Blocks = []view.DisplayBlock{
		{Kind: "section", Key: "first", Label: "First", Collapsed: true, Blocks: []view.DisplayBlock{{Kind: "text", Text: "unselected body"}}},
		{Kind: "section", Key: "second", Label: "Second", Collapsed: true, Blocks: report.Blocks[0].Tabs[1].Blocks},
		{Kind: "button", Action: &view.DisplayAction{Label: "Not published", ID: "forged"}},
	}
	m.openPluginView(m.cur, report, false)
	mustContain(t, m, "First", "Second")
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	mustContain(t, m, "See more")
	mustNotContain(t, m, "unselected body", "abc")
	x, y := viewCell(t, m, "See more")
	require.That(t, m.pointerShapeAt(x, y) == pointerHand)
	drain(t, m, pressAt(m, x, y))
	drain(t, m, releaseAt(m, x, y))
	x, y = viewCell(t, m, "abc")
	pressAt(m, x, y)
	dragAt(m, x+2, y)
	text, ok := clipboard(t, releaseAt(m, x+2, y))
	require.That(t, ok && text == "abc", text)
	x, y = viewCell(t, m, "Not published")
	drain(t, m, pressAt(m, x, y))
	drain(t, m, releaseAt(m, x, y))
	typeText(t, m, "/lookup")
	mustContain(t, m, "1/1", "See more")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "abc")
	clickCell(m, m.lay.mainX+2, m.lay.editorTop+1)
	typeText(t, m, "Z")
	require.That(t, m.inspectorOpen() && strings.Contains(m.cur.editor.Value(), "Z"))
	rect, ok := m.inspectorCloseRect()
	require.That(t, ok)
	clickCell(m, rect.x, rect.y)
	require.That(t, !m.inspectorOpen())
	noQueuedRequest(t, d)
}

func TestPluginViewTypedSessionAndNativeUsage(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	focusCommands(t, m, d, "live")
	m.setLanguage("en")
	m.setInfo(viewInfo())
	patchMeta(t, m, "live", func(meta *proto.SessionMeta) {
		meta.BindingEpoch = 9
		meta.Stats.ContextTokens = new(1234)
		meta.Stats.ContextWindow = 10000
	})
	expectPanelModels(t, d, "live")
	d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) { return viewReply("modal"), nil })
	typeText(t, m, "/stats")
	viewRequest(t, d, proto.MethodSessionCommands, nil) // slash completion after rebind
	press(t, m, key(tea.KeyEnter))
	var q proto.PluginRunParams
	viewRequest(t, d, proto.MethodPluginsRun, &q)
	require.That(t, q.Session == "live" && q.BindingEpoch != nil && *q.BindingEpoch == 9 && q.Name == "other.stats" && q.Binding == "", q)
	mustContain(t, m, "Native report")
	press(t, m, key(tea.KeyEscape))
	drain(t, m, event(m, proto.EventPluginCommandsChanged, proto.PluginCommands{}))
	drain(t, m, clickStat(t, m, "12.3%"))
	mustContain(t, m, "Tokens: 1234", "Window: 10000")
	noQueuedRequest(t, d)
}

func TestPluginViewSidebarReturn(t *testing.T) {
	t.Parallel()
	for _, container := range []string{"modal", "inspector"} {
		t.Run(container, func(t *testing.T) {
			m, d := modelFixture(t)
			info := viewInfo()
			info.PluginSidebar = []view.PluginCard{actionCard("side", 1)}
			m.setInfo(info)
			m.update(tea.WindowSizeMsg{Width: 42, Height: 24})
			m.sideFocus = true
			d.on(proto.MethodPluginsAct, func(proto.Frame) (any, *proto.Error) { return viewReply(container), nil })
			b := drawnAction(t, m, "side1")
			drain(t, m, pressAt(m, b.X+1, b.Y))
			viewRequest(t, d, proto.MethodPluginsAct, nil)
			mustContain(t, m, "Native report", "Budget: 42")
			press(t, m, key(tea.KeyEscape))
			mustContain(t, m, "[Done]")
			require.That(t, m.sideFocus && m.lay.fullSide)
			noQueuedRequest(t, d)
		})
	}
}

func TestPluginViewHeader(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	focusLive(t, m, d, "live")
	m.setLanguage("en")
	m.setInfo(viewInfo())
	patchMeta(t, m, "live", func(meta *proto.SessionMeta) { p := 42.5; meta.Stats.ContextPercent = &p })
	m.cur.editor.SetValue("/not a command")
	rev := m.cur.editor.Revision()
	d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) { v := viewReply("modal"); v.Editor = "evil"; return v, nil })
	cmd := clickStat(t, m, "42.5%")
	mustContain(t, m, "Loading")
	drain(t, m, cmd)
	var q proto.PluginRunParams
	f := viewRequest(t, d, proto.MethodPluginsRun, &q)
	require.That(t, q.Binding == "generation/18" && q.Name == "other.stats" && q.Session == "live" && q.BindingEpoch != nil && *q.BindingEpoch == 0 && q.Args == "", string(f.Params))
	mustContain(t, m, "Native report", "Budget: 42")
	x, y := viewCell(t, m, "Not published")
	drain(t, m, pressAt(m, x, y))
	drain(t, m, releaseAt(m, x, y))
	press(t, m, key(tea.KeyTab))
	typeText(t, m, "/abc")
	mustContain(t, m, "See more", "118", "abc", "1/1")
	press(t, m, key(tea.KeyEscape), key(tea.KeyEscape))
	require.That(t, m.top() == nil && m.cur.editor.Value() == "/not a command" && rev == m.cur.editor.Revision())
	noQueuedRequest(t, d)
}

func TestPluginViewFallbackAndReplacement(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	m.setLanguage("en")
	m.setInfo(viewInfo())
	fallback := func() {
		drain(t, m, clickStat(t, m, "Context"))
		mustContain(t, m, "Context usage", "Unavailable")
		press(t, m, key(tea.KeyEscape))
	}
	fallback() // no session
	focusLive(t, m, d, "live")
	patchMeta(t, m, "live", func(meta *proto.SessionMeta) { meta.BindingEpoch = 7 })
	expectPanelModels(t, d, "live")
	drain(t, m, event(m, proto.EventPluginCommandsChanged, proto.PluginCommands{Commands: []string{"other.stats"}}))
	fallback() // full replacement, no bindings
	noQueuedRequest(t, d)
	b := map[string]proto.PluginBinding{"header.ctx_stat": {Command: "demo.show", ID: "opaque"}}
	drain(t, m, event(m, proto.EventPluginCommandsChanged, proto.PluginCommands{Bindings: b}))
	fallback() // binding without its published command
	noQueuedRequest(t, d)
	drain(t, m, event(m, proto.EventPluginCommandsChanged, proto.PluginCommands{Commands: []string{"demo.show"}, Bindings: b}))
	d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) {
		return nil, &proto.Error{Code: proto.CodeUnavailable, Message: "error"}
	})
	fallback()
	var q proto.PluginRunParams
	viewRequest(t, d, proto.MethodPluginsRun, &q)
	require.That(t, q.Name == "demo.show" && q.Binding == "opaque" && q.BindingEpoch != nil && *q.BindingEpoch == 7)
	d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) { return proto.PluginRunResult{Editor: "/quit"}, nil })
	fallback()
	viewRequest(t, d, proto.MethodPluginsRun, nil)
	require.That(t, m.cur.editor.Value() == "")
	info := viewInfo()
	info.PluginCommands = nil
	m.setInfo(info)
	fallback()
	noQueuedRequest(t, d)
}

func TestPluginViewBindingLostWhileLoading(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"unload", "reload", "missing command", "close", "switch", "epoch", "disconnect"} {
		t.Run(reason, func(t *testing.T) {
			m, d := modelFixture(t)
			origin := focusLive(t, m, d, "live")
			m.setLanguage("en")
			m.setInfo(viewInfo())
			patchMeta(t, m, "live", func(meta *proto.SessionMeta) {
				meta.Stats.ContextTokens, meta.Stats.ContextWindow = new(1234), 10000
			})
			origin.editor.SetValue("/draft")
			rev := origin.editor.Revision()
			d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) {
				result := viewReply("inspector")
				result.Editor, result.Notify = "replace", "obsolete"
				return result, nil
			})
			gen := m.generation
			send := clickStat(t, m, "12.3%")
			require.That(t, send() == nil)
			var q proto.PluginRunParams
			viewRequest(t, d, proto.MethodPluginsRun, &q)
			require.That(t, q.Binding == "generation/18" && q.Session == "live")
			reply := wireMsg{gen: gen, Message: <-m.conn.Events()}
			mustContain(t, m, "Loading")
			change := proto.PluginCommands{}
			switch reason {
			case "missing command":
				change.Bindings = viewInfo().PluginBindings
			case "reload":
				change.Commands = []string{"other.stats"}
				change.Bindings = map[string]proto.PluginBinding{contextHost: {Command: "other.stats", ID: "generation/19"}}
			case "close":
				press(t, m, key(tea.KeyEscape))
			case "switch":
				m.activate(m.addTab("/other"))
				m.activate(origin)
			case "epoch":
				patchMeta(t, m, "live", func(meta *proto.SessionMeta) { meta.BindingEpoch++ })
				expectPanelModels(t, d, "live")
			case "disconnect":
				m.dropConnection()
			}
			drain(t, m, event(m, proto.EventPluginCommandsChanged, change))
			fallback := reason == "reload" || reason == "unload" || reason == "missing command"
			if fallback {
				mustContain(t, m, "Tokens: 1234", "Window: 10000")
			}
			drain(t, m, m.update(reply))
			mustNotContain(t, m, "Native report", "obsolete", "Loading")
			if fallback {
				mustContain(t, m, "Tokens: 1234", "Window: 10000")
				press(t, m, key(tea.KeyEscape))
			}
			require.That(t, m.top() == nil && !m.inspectorOpen())
			require.That(t, origin.editor.Value() == "/draft" && origin.editor.Revision() == rev)
			noQueuedRequest(t, d)
		})
	}
}

func TestPluginViewStaleActivation(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	origin := focusLive(t, m, d, "live")
	other := m.addTab("/other")
	m.setLanguage("en")
	m.setInfo(viewInfo())
	d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) { return viewReply("inspector"), nil })
	request := func() tea.Cmd { return clickStat(t, m, "Context") }
	stale := func(cmd tea.Cmd) {
		drain(t, m, cmd)
		viewRequest(t, d, proto.MethodPluginsRun, nil)
		mustNotContain(t, m, "Native report", "Loading")
		require.That(t, m.top() == nil && !m.inspectorOpen())
	}
	late := request()
	press(t, m, key(tea.KeyEscape))
	stale(late)
	late = request()
	m.activate(other)
	m.activate(origin)
	stale(late)
	late = request()
	patchMeta(t, m, "live", func(meta *proto.SessionMeta) { meta.BindingEpoch++ })
	expectPanelModels(t, d, "live")
	stale(late)
	late = request()
	newBindings := viewInfo().PluginBindings
	newBindings["header.ctx_stat"] = proto.PluginBinding{Command: "other.stats", ID: "generation/19"}
	drain(t, m, event(m, proto.EventPluginCommandsChanged, proto.PluginCommands{Commands: []string{"other.stats"}, Bindings: newBindings}))
	mustContain(t, m, "Context usage", "Unavailable")
	press(t, m, key(tea.KeyEscape))
	m.setInfo(viewInfo())
	stale(late)
	late = request()
	press(t, m, key(tea.KeyEscape))
	drain(t, m, request())
	viewRequest(t, d, proto.MethodPluginsRun, nil)
	mustContain(t, m, "Native report")
	drain(t, m, event(m, proto.EventPluginCommandsChanged, proto.PluginCommands{}))
	stale(late)
	m.setInfo(viewInfo())
	late = request()
	press(t, m, key(tea.KeyEscape))
	newer := request()
	drain(t, m, late)
	viewRequest(t, d, proto.MethodPluginsRun, nil)
	mustContain(t, m, "Loading")
	drain(t, m, newer)
	viewRequest(t, d, proto.MethodPluginsRun, nil)
	mustContain(t, m, "Native report")
	m.dropConnection()
	require.That(t, m.top() == nil && !m.inspectorOpen() && m.info.PluginBindings == nil)
	mustNotContain(t, m, "Native report")
	noQueuedRequest(t, d)
}

func TestPluginViewActionLifetime(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	hideAllDashboardWidgets(m)
	m.setInfo(viewInfo())
	m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{actionCard("d", 2)}}
	d.on(proto.MethodPluginsAct, func(proto.Frame) (any, *proto.Error) { return viewReply("inspector"), nil })
	run := func(id string) tea.Cmd {
		b := drawnAction(t, m, id)
		return m.click(tea.Mouse{Button: tea.MouseLeft, X: b.X + 1, Y: b.Y})
	}
	late := run("d1")
	next := run("d2")
	drain(t, m, late)
	viewRequest(t, d, proto.MethodPluginsAct, nil)
	require.That(t, !m.inspectorOpen())
	drain(t, m, next)
	viewRequest(t, d, proto.MethodPluginsAct, nil)
	mustContain(t, m, "Native report")
	press(t, m, key(tea.KeyEscape))
	origin := m.cur
	late = run("d1")
	m.activate(m.addTab("/new"))
	m.activate(origin)
	drain(t, m, late)
	viewRequest(t, d, proto.MethodPluginsAct, nil)
	require.That(t, !m.inspectorOpen())
	noQueuedRequest(t, d)
}

func TestPluginViewCommandAndAction(t *testing.T) {
	t.Parallel()
	m, d := wideFixture(t)
	m.setInfo(viewInfo())
	m.setLanguage("en")
	d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) { return viewReply("inspector"), nil })
	typeText(t, m, "/stats arg")
	press(t, m, key(tea.KeyEnter))
	var q proto.PluginRunParams
	viewRequest(t, d, proto.MethodPluginsRun, &q)
	require.That(t, q.Binding == "" && q.Name == "other.stats" && q.Args == "arg" && q.BindingEpoch == nil && m.inspectorOpen() && m.top() == nil, q)
	mustContain(t, m, "Native report", "Budget: 42")
	checkGeometry(t, m, 46, 20)
	press(t, m, key(tea.KeyTab))
	typeText(t, m, "/lookup")
	mustContain(t, m, "See more", "1/1")
	require.That(t, m.View().Cursor != nil)
	press(t, m, key(tea.KeyEnter), key(tea.KeyEnter))
	mustContain(t, m, "abc")
	x, y := viewCell(t, m, "← Back")
	require.That(t, m.pointerShapeAt(x, y) == pointerHand)
	clickCell(m, x, y)
	mustContain(t, m, "See more", "1/1")
	mustNotContain(t, m, "abc")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "abc")
	press(t, m, key(tea.KeyEscape), key(tea.KeyEscape), key(tea.KeyEscape))
	require.That(t, !m.inspectorOpen() && m.cur.editor.Value() == "")
	checkGeometry(t, m, 168, 32)
	drain(t, m, m.goHome())
	hideAllDashboardWidgets(m)
	m.dash.data = &view.Dashboard{PluginCards: []view.PluginCard{actionCard("d", 2)}}
	d.on(proto.MethodPluginsAct, func(proto.Frame) (any, *proto.Error) { return viewReply("modal"), nil })
	b := drawnAction(t, m, "d1")
	m.cur.editor.SetValue("keep")
	drain(t, m, m.click(tea.Mouse{Button: tea.MouseLeft, X: b.X + 1, Y: b.Y}))
	var a proto.PluginActParams
	viewRequest(t, d, proto.MethodPluginsAct, &a)
	require.That(t, a.ActionID == "d1" && m.top() != nil)
	mustContain(t, m, "Native report", "Budget: 42")
	press(t, m, key(tea.KeyEscape))
	typeText(t, m, "!")
	require.That(t, m.cur.editor.Value() == "keep!")
	noQueuedRequest(t, d)
}
