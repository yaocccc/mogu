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

func reportRow(title, value string, detail []view.DisplayBlock) view.DisplayRow {
	return view.DisplayRow{Collapsed: true, Key: title, Spans: []view.PluginSpan{{Text: title}}, Meta: []view.PluginSpan{{Text: value}}, Blocks: detail}
}

func samplePluginView() *view.PluginView {
	percent := 37.5
	return &view.PluginView{Container: "modal", Title: "Report", Blocks: []view.DisplayBlock{{Kind: "tabs", Tabs: []view.DisplayTab{
		{Title: "Overview", Blocks: []view.DisplayBlock{
			{Kind: "heading", Text: "Summary"},
			{Kind: "text", Text: "Plain **text**"},
			{Kind: "meter", Label: "Progress", Percent: &percent},
			{Kind: "table", Table: [][]string{{"Name", "Value"}, {"测试", "42"}}},
			{Kind: "list", Rows: []view.DisplayRow{reportRow("First", "123", []view.DisplayBlock{{Kind: "text", Text: "Details"}})}},
		}},
		{Title: "More", Blocks: []view.DisplayBlock{{Kind: "text", Text: "Other page"}, {Kind: "list"}}},
	}}}}
}

func TestPluginPanelContextBeforeActivity(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	row := reportRow("Activity", "", []view.DisplayBlock{{Kind: "text", Text: "ACTIVITY_BODY"}})
	doc := &view.PluginView{Container: "inspector", Title: "Task", Blocks: []view.DisplayBlock{
		{Kind: "section", Label: "Context and constraints", Collapsed: true, Blocks: []view.DisplayBlock{{Kind: "text", Text: "CONTEXT_BODY"}}},
		{Kind: "list", Rows: []view.DisplayRow{row}},
	}}
	m.openPluginView(m.cur, doc, false)
	mustContain(t, m, "Context and constraints", "Activity")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "CONTEXT_BODY")
	mustNotContain(t, m, "ACTIVITY_BODY")
	press(t, m, key(tea.KeyDown), key(tea.KeyEnter))
	mustContain(t, m, "CONTEXT_BODY", "ACTIVITY_BODY")
	typeText(t, m, "/activity")
	mustContain(t, m, "1/1")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "CONTEXT_BODY", "ACTIVITY_BODY")
	noQueuedRequest(t, d)
}

func TestPluginPanelRendering(t *testing.T) {
	t.Parallel()
	m, _ := modelFixture(t)
	doc := samplePluginView()
	const unsafe = "\x1b]52;c;EVIL\x07\x1b[2J\u202e\x00"
	doc.Title += unsafe
	tab := &doc.Blocks[0].Tabs[0]
	tab.Title += unsafe
	for i := range tab.Blocks {
		tab.Blocks[i].Text += unsafe
	}
	tab.Blocks[2].Label += unsafe
	tab.Blocks[3].Table[0][0] += unsafe
	tab.Blocks[3].Table[1][1] += unsafe
	tab.Blocks[4].Rows[0].Spans[0].Text += unsafe
	tab.Blocks[4].Rows[0].Meta[0].Text += unsafe
	tab.Blocks[4].Rows[0].Blocks[0].Text += unsafe
	m.openPluginView(m.cur, doc, false)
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
	t.Parallel()
	m, _ := modelFixture(t)
	th := m.opts.Theme
	doc := samplePluginView()
	blocks := doc.Blocks[0].Tabs[0].Blocks
	blocks[0].Spans = []view.PluginSpan{{Text: "进度", Tone: "success"}}
	blocks[1].Spans = []view.PluginSpan{{Text: "one two ", Tone: "warning"}, {Text: "中文测试", Tone: "danger"}}
	blocks[4].Rows[0].Blocks = blocks[:2:2]
	m.openPluginView(m.cur, doc, false)
	raw := m.View().Content
	for _, s := range []string{bold("进度", th.Success), paint("one two ", th.Warning), paint("中文测试", th.Error)} {
		require.That(t, strings.Contains(raw, s), s)
	}
	typeText(t, m, "/two 中文")
	mustContain(t, m, "1/1", "First", "中文测试")
	press(t, m, key(tea.KeyEscape))
	typeText(t, m, "/Plain")
	mustContain(t, m, "0/1")
}

func TestPluginPanelSplitNavigation(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	doc := samplePluginView()
	tab := &doc.Blocks[0].Tabs[1]
	for i := range 40 {
		tab.Blocks[1].Rows = append(tab.Blocks[1].Rows, reportRow(fmt.Sprintf("Item%02d", i), "", []view.DisplayBlock{{Kind: "text", Text: fmt.Sprintf("Preview%02d\n", i) + strings.Repeat("中文\n", 50) + "END"}}))
	}
	doc.Blocks[0].Tabs[0].Blocks = []view.DisplayBlock{{Kind: "text", Text: strings.Repeat("A", 60)}}
	m.openPluginView(m.cur, doc, false)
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
	t.Parallel()
	m, _ := modelFixture(t)
	doc := samplePluginView()
	doc.Blocks[0].Tabs[1].Title = "Tools"
	doc.Blocks[0].Tabs[1].Blocks[1].Rows = []view.DisplayRow{reportRow("grep", "368", []view.DisplayBlock{
		{Kind: "text", Text: "Search file contents " + strings.Repeat("description ", 16)},
		{Kind: "table", Table: [][]string{{"Parameter", "Type", "Required"}, {"pattern"}, {"path"}, {"glob"}, {"ignoreCase", "boolean", "No"}}},
	})}
	m.openPluginView(m.cur, doc, false)
	checkGeometry(t, m, 110, 34)
	press(t, m, key(tea.KeyTab))
	mustContain(t, m, "▎ grep", "Search file contents")
	press(t, m, key(tea.KeyEnter))
	mustContain(t, m, "▎ grep", "┃", "Search file contents", "ignoreCase", "boolean")
}

func TestPluginPanelSearch(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	m.setLanguage("en")
	m.cur.editor.SetValue("keep this draft")
	doc := samplePluginView()
	tab := &doc.Blocks[0].Tabs[0]
	tab.Blocks[4].Rows = append(tab.Blocks[4].Rows,
		reportRow("Second", "Label", []view.DisplayBlock{
			{Kind: "table", Table: [][]string{{"Parameter", "Type"}, {"ignoreCase", "Boolean"}}},
		}),
		reportRow("Third", "", []view.DisplayBlock{{Kind: "text", Text: "A 中文 [x]. description"}}),
	)
	m.openPluginView(m.cur, doc, false)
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
	t.Parallel()
	m, d := modelFixture(t)
	m.setLanguage("zh")
	doc := samplePluginView()
	tab := &doc.Blocks[0].Tabs[0]
	for i := range 40 {
		tab.Blocks[4].Rows = append(tab.Blocks[4].Rows, reportRow(fmt.Sprintf("Record%02d", i), "", []view.DisplayBlock{{Kind: "text", Text: fmt.Sprintf("Preview%02d", i)}}))
	}
	m.openPluginView(m.cur, doc, false)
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
	t.Parallel()
	m, d := modelFixture(t)
	m.update(tea.WindowSizeMsg{Width: 58, Height: 30})
	doc := samplePluginView()
	for i := range 40 {
		doc.Blocks[0].Tabs[0].Blocks[4].Rows = append(doc.Blocks[0].Tabs[0].Blocks[4].Rows, reportRow(fmt.Sprintf("Record%02d", i), "long trailing label", []view.DisplayBlock{{Kind: "text", Text: strings.Repeat("中文", 800) + "END"}}))
	}
	m.openPluginView(m.cur, doc, false)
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
	t.Parallel()
	m, _ := modelFixture(t)
	doc := samplePluginView()
	doc.Title = strings.Repeat("报告", 20)
	doc.Blocks[0].Tabs[0].Blocks[3].Table = [][]string{{"One", "Two", "Three"}, {"A", strings.Repeat("你好", 80), "Tail"}}
	m.openPluginView(m.cur, doc, false)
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

func TestPluginsRunViewSessionBinding(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		live  bool
		epoch uint64
		cold  bool // a Codex session without a Pi writer
	}{
		{"draft", false, 0, false},
		{"zero", true, 0, false}, {"bound", true, 9, false},
		{"cold codex", true, 0, true},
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
				if tc.cold {
					var preview proto.ModelsPreviewParams
					viewRequest(t, d, proto.MethodModelsPreview, &preview)
					require.That(t, preview.Cwd == m.cur.cwd, preview)
				} else if tc.epoch != 0 {
					expectPanelModels(t, d, "a")
				}
			}
			m.setInfo(proto.DaemonInfo{PluginCommands: []string{"example.show"}})
			d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) {
				return proto.PluginRunResult{Open: samplePluginView(), Editor: "draft", Notify: "done"}, nil
			})
			typeText(t, m, "/show arg")
			press(t, m, key(tea.KeyEnter))
			var params proto.PluginRunParams
			f := viewRequest(t, d, proto.MethodPluginsRun, &params)
			require.That(t, params.Binding == "" && params.Name == "example.show" && params.Args == "arg" && m.cur.editor.Value() == "draft" && m.toast.text == "done", string(f.Params))
			if tc.live {
				require.That(t, params.Session == "a" && params.BindingEpoch != nil && *params.BindingEpoch == tc.epoch, string(f.Params))
			} else {
				require.That(t, !strings.Contains(string(f.Params), "session") && !strings.Contains(string(f.Params), "bindingEpoch"), string(f.Params))
			}
			mustContain(t, m, "Summary", "First", "123")
		})
	}
}

func TestPluginsRunPanelOwnership(t *testing.T) {
	t.Parallel()
	m, d := modelFixture(t)
	origin := focusLive(t, m, d, "a")
	other := m.addTab("/other")
	d.on(proto.MethodPluginsRun, func(proto.Frame) (any, *proto.Error) {
		return proto.PluginRunResult{Open: samplePluginView()}, nil
	})
	run := func() tea.Cmd {
		origin.editor.SetValue("/example.show")
		return m.runPlugin("example.show", "")
	}
	late := run()
	m.activate(other)
	drain(t, m, late)
	viewRequest(t, d, proto.MethodPluginsRun, nil)
	require.That(t, m.top() == nil, "panel opened on a different tab")
	m.activate(origin)
	late = run()
	m.activate(other)
	m.activate(origin)
	drain(t, m, late)
	viewRequest(t, d, proto.MethodPluginsRun, nil)
	require.That(t, m.top() == nil, "panel survived a tab switch")
	late = run()
	origin.session = "different"
	drain(t, m, late)
	viewRequest(t, d, proto.MethodPluginsRun, nil)
	require.That(t, m.top() == nil, "accepted wrong session")
	origin.session = "a"
	late = run()
	p := m.prompt("", "Prompt", "", "", nil)
	drain(t, m, late)
	viewRequest(t, d, proto.MethodPluginsRun, nil)
	require.That(t, m.top() == p && len(m.modals) == 1, "displaced popup")
	m.pop(p)
	late = run()
	origin.editor.SetValue("new draft")
	drain(t, m, late)
	viewRequest(t, d, proto.MethodPluginsRun, nil)
	require.That(t, m.top() == nil && origin.editor.Value() == "new draft", "displaced typing")
	late = run()
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) { meta.BindingEpoch++ })
	expectPanelModels(t, d, "a")
	drain(t, m, late)
	viewRequest(t, d, proto.MethodPluginsRun, nil)
	require.That(t, m.top() == nil, "accepted stale binding")
	approval := proto.Dialog{ID: "q", Method: "confirm", Title: "Approve?"}
	late = run()
	withDialogs(t, m, "a", approval)
	drain(t, m, late)
	viewRequest(t, d, proto.MethodPluginsRun, nil)
	require.That(t, m.top() == nil && origin.ask != nil, "displaced approval")
	withDialogs(t, m, "a")
	open := func() {
		drain(t, m, run())
		viewRequest(t, d, proto.MethodPluginsRun, nil)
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
	expectPanelModels(t, d, "a")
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
