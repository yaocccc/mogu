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
		PluginWidgets:  []proto.PluginWidget{{Kind: "sidebar", ID: "todo.tasks", Title: "Todo"}},
		PluginCommands: []string{"other.stats"},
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
	m, d := modelFixture(t)
	m.setLanguage("en")
	m.cur.editor.SetValue("untouched")
	report := viewReply("inspector").Open
	report.Blocks = []view.DisplayBlock{
		{Kind: "section", Key: "first", Label: "First", Collapsed: true, Blocks: []view.DisplayBlock{{Kind: "text", Text: "unselected body"}}},
		{Kind: "section", Key: "second", Label: "Second", Collapsed: true, Blocks: report.Blocks[0].Tabs[1].Blocks},
		{Kind: "button", Action: &view.DisplayAction{Label: "Not published", ID: "forged"}},
	}
	m.openPluginView(report)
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

func TestPluginViewTypedSession(t *testing.T) {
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
	require.That(t, q.Session == "live" && q.BindingEpoch != nil && *q.BindingEpoch == 9 && q.Name == "other.stats", q)
	mustContain(t, m, "Native report")
	press(t, m, key(tea.KeyEscape))
	x, y := cellOf(t, m, "12.3%")
	clickAt(t, m, x, y)
	require.That(t, m.top() == nil && !m.inspectorOpen())
	noQueuedRequest(t, d)
}

func TestPluginViewSidebarReturn(t *testing.T) {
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

func TestPluginViewActionLifetime(t *testing.T) {
	m, d := wideFixture(t)
	m.setInfo(viewInfo())
	m.info.PluginSidebar = []view.PluginCard{actionCard("d", 2)}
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
	m, d := wideFixture(t)
	m.setInfo(viewInfo())
	m.setLanguage("en")
	d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) { return viewReply("inspector"), nil })
	typeText(t, m, "/stats arg")
	press(t, m, key(tea.KeyEnter))
	var q proto.PluginRunParams
	viewRequest(t, d, proto.MethodPluginsRun, &q)
	require.That(t, q.Name == "other.stats" && q.Args == "arg" && q.BindingEpoch == nil && m.inspectorOpen() && m.top() == nil, q)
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
	drain(t, m, m.newDraft())
	m.info.PluginSidebar = []view.PluginCard{actionCard("d", 2)}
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
