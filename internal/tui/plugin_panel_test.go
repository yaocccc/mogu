package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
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
	mustContain(t, m, "Details")
	mustNotContain(t, m, "Other page")
	press(t, m, key(tea.KeyEnter))
	check()
	mustContain(t, m, "Summary", "Details", "┃")
	checkGeometry(t, m, 58, 24)
	mustContain(t, m, "Details")
	mustNotContain(t, m, "Summary")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "Summary", "▎ First")
	mustNotContain(t, m, "Details")
}

func TestPluginPanelInlineStylesAndSearch(t *testing.T) {
	m, _ := modelFixture(t)
	th := m.opts.Theme
	blocks := []proto.PluginPanelBlock{
		{Kind: "heading", Text: "进度", Spans: []view.PluginSpan{{Text: "进度", Tone: "success"}}},
		{Kind: "text", Text: "one two 中文测试", Spans: []view.PluginSpan{{Text: "one two ", Tone: "warning"}, {Text: "中文测试", Tone: "danger"}}},
		{Kind: "meter", Text: "用量", Value: 0.5, Spans: []view.PluginSpan{{Text: "用量", Tone: "muted"}}},
	}
	rows := m.panelBlocks(blocks, 5)
	want := []string{bold("进度", th.Success), paint("one", th.Warning), paint("two", th.Warning), paint("中文", th.Error), paint("测试", th.Error), paint("用量", th.Muted)}
	require.That(t, len(rows) == len(want)+1, rows)
	for i, line := range want {
		require.That(t, rows[i] == line, i, rows[i], line)
	}
	for _, row := range rows {
		require.That(t, ansi.StringWidth(row) <= 5, row)
	}
	meter := m.panelBlocks(blocks[2:], 24)[0]
	require.That(t, strings.HasPrefix(meter, paint("用量", th.Muted)+" ") && strings.HasSuffix(ansi.Strip(meter), " 50%") && ansi.StringWidth(meter) == 24, meter)
	blocks[1].Spans[0].Text = "injected"
	item := proto.PluginPanelItem{Detail: blocks}
	require.That(t, panelItemMatches(item, "two 中文") && !panelItemMatches(item, "injected"))
	plain := m.panelBlocks(blocks[1:2], 32)
	require.That(t, len(plain) == 1 && plain[0] == paint(blocks[1].Text, th.Text), plain)
}

func TestPluginPanelSplitNavigation(t *testing.T) {
	m, d := modelFixture(t)
	doc := samplePluginPanel()
	tab := &doc.Tabs[1]
	for i := range 40 {
		tab.Items = append(tab.Items, proto.PluginPanelItem{
			Title:  fmt.Sprintf("Item%02d", i),
			Detail: []proto.PluginPanelBlock{{Kind: "text", Text: fmt.Sprintf("Preview%02d\n", i) + strings.Repeat("中文\n", 50) + "END"}},
		})
	}
	doc.Tabs[0].Items = nil
	doc.Tabs[0].Blocks = []proto.PluginPanelBlock{{Kind: "text", Text: strings.Repeat("A", 60)}}
	m.openPluginPanel(m.cur, doc)
	checkGeometry(t, m, 110, 34)
	mustContain(t, m, strings.Repeat("A", 60))
	press(t, m, key(tea.KeyTab))
	mustContain(t, m, "Other page", "▎ Item00", "Preview00", "Item01")
	press(t, m, key(tea.KeyDown))
	mustContain(t, m, "▎ Item01", "Preview01")
	mustNotContain(t, m, "Preview00")
	press(t, m, key(tea.KeyPgDown))
	mustContain(t, m, fmt.Sprintf("Preview%02d", m.lay.popup.rows))
	press(t, m, key(tea.KeyEnd), key(tea.KeyUp))
	mustContain(t, m, "▎ Item38", "Preview38")
	before := screen(m)
	press(t, m, key(tea.KeyRight))
	mustContain(t, m, "┃", "▎ Item38", "Preview38")
	press(t, m, key(tea.KeyPgDown))
	mustNotContain(t, m, "Preview38", "END")
	press(t, m, key(tea.KeyEnd))
	mustContain(t, m, "▎ Item38", "END")
	press(t, m, key(tea.KeyLeft))
	require.That(t, screen(m) == before, "lost list position on back")
	press(t, m, key(tea.KeyEnter))
	checkGeometry(t, m, 48, 16)
	mustContain(t, m, "Preview38")
	mustNotContain(t, m, "Item39", "▎ Item38")
	checkGeometry(t, m, 110, 34)
	mustContain(t, m, "┃", "▎ Item38", "Preview38")
	press(t, m, key(tea.KeyEscape))
	require.That(t, screen(m) == before, "lost selection across resize")
	press(t, m, key(tea.KeyHome))
	mustContain(t, m, "▎ Item00", "Preview00")

	g := m.lay.popup
	mouse := tea.Mouse{X: m.lay.mainX + g.x + g.optionLeft, Y: g.y + g.optionY + 3, Button: tea.MouseLeft}
	drain(t, m, m.click(mouse))
	mustContain(t, m, "▎ Item02", "Preview02")
	mouse.Button = tea.MouseWheelDown
	m.wheel(mouse)
	mustContain(t, m, "▎ Item05", "Preview05")
	mouse.X += g.w / 2
	mouse.Button = tea.MouseLeft
	drain(t, m, m.click(mouse))
	mustContain(t, m, "┃", "Preview05")
	mouse.Button = tea.MouseWheelDown
	m.wheel(mouse)
	mustContain(t, m, "▎ Item05", "中文")
	mustNotContain(t, m, "Preview05")
	mouse.X -= g.w / 2
	mouse.Button = tea.MouseLeft
	drain(t, m, m.click(mouse))
	mustContain(t, m, "▎ Item02", "Preview02")
	mustNotContain(t, m, "┃")
	press(t, m, key(tea.KeyTab))
	mustContain(t, m, strings.Repeat("A", 60))
	mustNotContain(t, m, "Item05")
	noQueuedRequest(t, d)
}

func TestPluginPanelPreviewTable(t *testing.T) {
	m, _ := modelFixture(t)
	doc := samplePluginPanel()
	doc.Tabs[1].Title = "Tools"
	doc.Tabs[1].Items = []proto.PluginPanelItem{{Title: "grep", Value: "368", Detail: []proto.PluginPanelBlock{
		{Kind: "text", Text: "Search file contents " + strings.Repeat("description ", 16)},
		{Kind: "table", Rows: [][]string{{"Parameter", "Type", "Required"}, {"pattern"}, {"path"}, {"glob"}, {"ignoreCase", "boolean", "No"}}},
	}}}
	m.openPluginPanel(m.cur, doc)
	checkGeometry(t, m, 110, 34)
	press(t, m, key(tea.KeyTab))
	mustContain(t, m, "▎ grep", "Search file contents")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "▎ grep", "┃", "Search file contents", "ignoreCase", "boolean")
}

func TestPluginPanelSearch(t *testing.T) {
	m, d := modelFixture(t)
	m.setLanguage("en")
	m.cur.editor.SetValue("keep this draft")
	doc := samplePluginPanel()
	tab := &doc.Tabs[0]
	tab.Items = append(tab.Items,
		proto.PluginPanelItem{Title: "Second", Value: "Label", Detail: []proto.PluginPanelBlock{
			{Kind: "table", Rows: [][]string{{"Parameter", "Type"}, {"ignoreCase", "Boolean"}}},
		}},
		proto.PluginPanelItem{Title: "Third", Detail: []proto.PluginPanelBlock{{Kind: "text", Text: "A 中文 [x]. description"}}},
	)
	m.openPluginPanel(m.cur, doc)
	checkGeometry(t, m, 110, 34)
	mustContain(t, m, "/ search", "▎ First", "Details")
	typeText(t, m, "/iGnOrEcAsE")
	mustContain(t, m, "Search: iGnOrEcAsE", "1/3", "▎ Second", "Boolean")
	mustNotContain(t, m, "Summary", "First", "Third", "Details")
	require.That(t, m.View().Cursor != nil, "search lost the IME caret")
	press(t, m, key('!'))
	mustContain(t, m, "No matches", "0/3")
	mustNotContain(t, m, "Second", "Boolean")
	press(t, m, key(tea.KeyDown), key(tea.KeyBackspace))
	mustContain(t, m, "▎ Second", "Boolean")
	press(t, m, key('u', tea.ModCtrl))
	mustContain(t, m, "3/3", "▎ First", "Summary")
	press(t, m, tea.KeyPressMsg{Code: tea.KeyExtended, Text: "中文\x1b]52;c;EVIL\x07"}, key(' '))
	drain(t, m, m.update(tea.PasteMsg{Content: "[X].\x1b]52;c;EVIL\x07\u202e\nDESC"}))
	mustContain(t, m, "Search: 中文 [X]. DESC", "1/3", "▎ Third", "description")
	mustNotContain(t, m, "EVIL", "\u202e", "Boolean")
	press(t, m, key(tea.KeyEnter))
	drain(t, m, m.update(tea.PasteMsg{Content: "ignored"}))
	mustContain(t, m, "esc clear", "▎ Third")
	mustNotContain(t, m, "┃")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "┃", "description")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "▎ Third", "1/3")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "▎ First", "Summary")
	mustNotContain(t, m, "Search:")
	typeText(t, m, "/aBeL")
	mustContain(t, m, "▎ Second", "1/3")
	for _, w := range []int{32, 18, 10} {
		checkGeometry(t, m, w, 12)
	}
	checkGeometry(t, m, 110, 34)
	mustContain(t, m, "Search: aBeL", "▎ Second")
	press(t, m, key(tea.KeyTab))
	mustContain(t, m, "Other page")
	mustNotContain(t, m, "Search:", "/ search")
	typeText(t, m, "/ignored")
	press(t, m, key(tea.KeyTab))
	mustContain(t, m, "▎ First", "Summary")
	mustNotContain(t, m, "Search:")
	press(t, m, key(tea.KeyEscape))
	require.That(t, m.top() == nil && m.cur.editor.Value() == "keep this draft", "search leaked into composer")
	noQueuedRequest(t, d)
}

func TestPluginPanelSearchNavigation(t *testing.T) {
	m, d := modelFixture(t)
	m.setLanguage("zh")
	doc := samplePluginPanel()
	tab := &doc.Tabs[0]
	for i := range 40 {
		tab.Items = append(tab.Items, proto.PluginPanelItem{
			Title:  fmt.Sprintf("Record%02d", i),
			Detail: []proto.PluginPanelBlock{{Kind: "text", Text: fmt.Sprintf("Preview%02d", i)}},
		})
	}
	m.openPluginPanel(m.cur, doc)
	checkGeometry(t, m, 48, 18)
	press(t, m, key(tea.KeyEnd), key(tea.KeyUp))
	mustContain(t, m, "▎ Record38")
	before := screen(m)
	typeText(t, m, "/RECORD")
	mustContain(t, m, "▎ Record00", "40/41")
	press(t, m, key(tea.KeyDown))
	mustContain(t, m, "▎ Record01")
	press(t, m, key(tea.KeyEnter), key(tea.KeyEnd), key(tea.KeyUp), key(tea.KeyUp))
	mustContain(t, m, "▎ Record37")
	filtered := screen(m)
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "Preview37")
	mustNotContain(t, m, "Record38")
	press(t, m, key(tea.KeyEscape))
	require.That(t, screen(m) == filtered, "back lost filtered selection or scroll")
	press(t, m, key(tea.KeyEscape))
	require.That(t, screen(m) == before, "clear lost original selection or scroll")
	typeText(t, m, "/record0")
	checkGeometry(t, m, 110, 34)
	mustContain(t, m, "10/41", "Preview00")
	g := m.lay.popup
	mouse := tea.Mouse{Button: tea.MouseLeft, X: m.lay.mainX + g.x + g.optionLeft, Y: g.y + g.optionY + 2}
	drain(t, m, m.click(mouse))
	mustContain(t, m, "▎ Record02", "Preview02")
	mouse.Button = tea.MouseWheelDown
	m.wheel(mouse)
	mustContain(t, m, "▎ Record05", "Preview05")
	checkGeometry(t, m, 48, 18)
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "Preview05")
	press(t, m, key(tea.KeyEscape))
	typeText(t, m, "/Z")
	mustContain(t, m, "搜索: record0Z", "0/41", "无匹配项")
	press(t, m, key(tea.KeyEnter), key(tea.KeyEnter))
	mustContain(t, m, "无匹配项")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "▎ Record38")
	noQueuedRequest(t, d)
}

func TestPluginPanelNarrowNavigation(t *testing.T) {
	m, d := modelFixture(t)
	m.update(tea.WindowSizeMsg{Width: 58, Height: 30})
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
		cold          bool // a Codex session without a Pi writer
	}{
		{"legacy", false, true, 1, false}, {"draft", true, false, 0, false},
		{"zero", true, true, 0, false}, {"bound", true, true, 9, false},
		{"cold codex", true, true, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d := modelFixture(t)
			if tc.live {
				focusLive(t, m, d, "a")
				patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
					meta.BindingEpoch = tc.epoch
					if tc.cold {
						meta.Source, meta.Phase = "codex", proto.PhaseCold
					}
				})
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
