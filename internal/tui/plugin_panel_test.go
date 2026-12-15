package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func samplePluginPanel() *proto.PluginPanel {
	return &proto.PluginPanel{Title: "Report", Tabs: []proto.PluginPanelTab{
		{Title: "Overview", Blocks: []proto.PluginPanelBlock{
			{Kind: "heading", Text: "Summary"},
			{Kind: "text", Text: "Plain **text**"},
			{Kind: "meter", Text: "Progress", Value: 0.375},
			{Kind: "table", Rows: [][]string{{"Name", "Value"}, {"测试", "42"}}},
		}, Items: []proto.PluginPanelItem{{Title: "First", Value: "123", Detail: []proto.PluginPanelBlock{{Kind: "text", Text: "Details"}}}}},
		{Title: "More", Blocks: []proto.PluginPanelBlock{{Kind: "text", Text: "Other page"}}},
	}}
}

func TestPluginPanelRendering(t *testing.T) {
	m, _ := modelFixture(t)
	doc := samplePluginPanel()
	const unsafe = "\x1b]52;c;EVIL\x07\x1b[2J\u202e\x00"
	doc.Title += unsafe
	tab := &doc.Tabs[0]
	tab.Title += unsafe
	for i := range tab.Blocks {
		tab.Blocks[i].Text += unsafe
	}
	tab.Blocks[3].Rows[0][0] += unsafe
	tab.Blocks[3].Rows[1][1] += unsafe
	tab.Items[0].Title += unsafe
	tab.Items[0].Value += unsafe
	tab.Items[0].Detail[0].Text += unsafe
	m.openPluginPanel(m.cur, doc)
	check := func() {
		t.Helper()
		box, g := m.renderPopup(m.top(), 68, 24)
		for _, row := range box {
			require.That(t, ansi.StringWidth(row) == g.w && !strings.ContainsAny(row, "\x00\x07\n\u202e") &&
				!strings.Contains(row, "EVIL") && !strings.Contains(row, "\x1b[2J"), row)
		}
	}
	check()
	mustContain(t, m, "Report", "Overview", "More", "Summary", "Plain **text**", "Progress", "38%", "Name", "Value", "测试", "42", "▎ First", "123", "esc")
	mustNotContain(t, m, "Details", "Other page")
	press(t, m, key(tea.KeyEnter))
	check()
	mustContain(t, m, "Details")
	mustNotContain(t, m, "Summary")
}

func TestPluginPanelNavigation(t *testing.T) {
	m, d := modelFixture(t)
	doc := samplePluginPanel()
	for i := range 40 {
		doc.Tabs[0].Items = append(doc.Tabs[0].Items, proto.PluginPanelItem{
			Title: fmt.Sprintf("Record%02d", i), Value: "long trailing label",
			Detail: []proto.PluginPanelBlock{{Kind: "text", Text: strings.Repeat("中文", 800) + "END"}},
		})
	}
	m.openPluginPanel(m.cur, doc)
	mustContain(t, m, "▎ First")
	for range 24 {
		press(t, m, key(tea.KeyDown))
	}
	mustContain(t, m, "▎ Record23")
	before := screen(m)
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "Record23", "中文")
	mustNotContain(t, m, "Record24", "END")
	press(t, m, key(tea.KeyPgDown))
	mustNotContain(t, m, "Record23")
	press(t, m, key(tea.KeyEnd))
	mustContain(t, m, "END")
	press(t, m, key(tea.KeyLeft))
	require.That(t, screen(m) == before, "lost list position on back")
	press(t, m, key(tea.KeyEnter), key(tea.KeyEscape))
	require.That(t, screen(m) == before, "esc did not restore list")
	press(t, m, key(tea.KeyTab))
	mustContain(t, m, "Other page")
	press(t, m, key(tea.KeyTab, tea.ModShift))
	mustContain(t, m, "Summary")
	press(t, m, key(tea.KeyLeft))
	mustContain(t, m, "Other page")
	press(t, m, key(tea.KeyRight))
	mustContain(t, m, "Summary")
	g := m.lay.popup
	click := func(x, y int) {
		drain(t, m, m.click(tea.Mouse{Button: tea.MouseLeft, X: m.lay.mainX + g.x + x, Y: g.y + y}))
	}
	click(g.optionLeft, g.optionY+6)
	mustContain(t, m, "Details")
	click(g.optionLeft+12, 1)
	mustContain(t, m, "Other page")
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.top() == nil, "esc did not dismiss panel")
	noQueuedRequest(t, d)
}

func TestPluginPanelNarrowScroll(t *testing.T) {
	m, _ := modelFixture(t)
	doc := samplePluginPanel()
	doc.Title = strings.Repeat("报告", 20)
	doc.Tabs[0].Blocks[3].Rows = [][]string{{"One", "Two", "Three"}, {"A", strings.Repeat("你好", 80), "Tail"}}
	m.openPluginPanel(m.cur, doc)
	for _, w := range []int{60, 32, 19, 10, 23} {
		checkGeometry(t, m, w, 12)
	}
	mustContain(t, m, "Summary")
	m.wheel(tea.Mouse{Button: tea.MouseWheelDown})
	mustNotContain(t, m, "Summary")
	press(t, m, key(tea.KeyEnd))
	mustContain(t, m, "Tail", "First")
	press(t, m, key(tea.KeyHome))
	mustContain(t, m, "Summary")
}

func TestPluginsRunPanelNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name          string
		feature, live bool
		epoch         uint64
	}{
		{"legacy", false, true, 1}, {"draft", true, false, 0},
		{"zero", true, true, 0}, {"bound", true, true, 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d := modelFixture(t)
			if tc.live {
				focusLive(t, m, d, "a")
				patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.BindingEpoch = tc.epoch })
			}
			info := proto.DaemonInfo{Features: []string{proto.FeaturePlugins}, PluginCommands: []string{"example.show"}}
			if tc.feature {
				info.Features = append(info.Features, proto.FeaturePluginPanels)
			}
			m.setInfo(info)
			d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) {
				return proto.PluginRunResult{Panel: samplePluginPanel(), Editor: "draft", Notify: "done"}, nil
			})
			m.cur.editor.SetValue("/show arg")
			press(t, m, key(tea.KeyEnter))
			var params proto.PluginRunParams
			f := expect(t, d, proto.MethodPluginsRun, &params)
			require.That(t, params.Name == "example.show" && params.Args == "arg" && m.cur.editor.Value() == "draft" && m.toast.text == "done", string(f.Params))
			if tc.live && tc.feature {
				require.That(t, params.Session == "a" && params.BindingEpoch != nil && *params.BindingEpoch == tc.epoch, string(f.Params))
			} else {
				require.That(t, !strings.Contains(string(f.Params), "session") && !strings.Contains(string(f.Params), "bindingEpoch"), string(f.Params))
			}
			if tc.feature {
				mustContain(t, m, "Summary")
			} else {
				require.That(t, m.top() == nil)
			}
		})
	}
}

func TestPluginsRunPanelOwnership(t *testing.T) {
	m, d := modelFixture(t)
	origin := focusLive(t, m, d, "a")
	other := m.addTab("/other")
	m.info.Features = append(m.info.Features, proto.FeaturePluginPanels)
	d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) {
		return proto.PluginRunResult{Panel: samplePluginPanel()}, nil
	})
	run := func() tea.Cmd {
		origin.editor.SetValue("/example.show")
		return m.runPlugin("example.show", "")
	}
	late := run()
	m.activate(other)
	drain(t, m, late)
	require.That(t, m.top() == nil, "panel opened on a different tab")
	m.activate(origin)
	late = run()
	m.activate(other)
	m.activate(origin)
	drain(t, m, late)
	require.That(t, m.top() == nil, "panel survived a tab switch")
	late = run()
	origin.session = "different"
	drain(t, m, late)
	require.That(t, m.top() == nil, "accepted wrong session")
	origin.session = "a"
	late = run()
	p := m.prompt("", "Prompt", "", "", nil)
	drain(t, m, late)
	require.That(t, m.top() == p && len(m.modals) == 1, "displaced popup")
	m.pop(p)
	late = run()
	origin.editor.SetValue("new draft")
	drain(t, m, late)
	require.That(t, m.top() == nil && origin.editor.Value() == "new draft", "displaced typing")
	late = run()
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.BindingEpoch++ })
	drain(t, m, late)
	require.That(t, m.top() == nil, "accepted stale binding")
	approval := proto.Dialog{ID: "q", Method: "confirm", Title: "Approve?"}
	late = run()
	withDialogs(t, m, "a", approval)
	drain(t, m, late)
	require.That(t, m.top() == nil && origin.ask != nil, "displaced approval")
	withDialogs(t, m, "a")
	open := func() {
		drain(t, m, run())
		mustContain(t, m, "Summary")
	}
	open()
	withDialogs(t, m, "a", approval)
	require.That(t, m.top() == nil && origin.ask != nil, "hid new approval")
	withDialogs(t, m, "a")
	open()
	m.activate(other)
	require.That(t, m.top() == nil, "panel followed tab switch")
	m.activate(origin)
	open()
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.BindingEpoch++ })
	require.That(t, m.top() == nil, "panel remained open across rebind")
	open()
	origin.editor.SetValue("keep this draft")
	m.closedByDaemon(origin)
	require.That(t, m.top() == nil && origin.session == "", "panel remained on a detached draft")
	focusLive(t, m, d, "b")
	origin = m.cur
	open()
	m.dropConnection()
	require.That(t, m.top() == nil, "panel remained open after disconnect")
}
