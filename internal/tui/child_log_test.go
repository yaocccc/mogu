package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func logTool(d *fakeDaemon) view.Item {
	item := taskDetailFixture()
	item.Display.GenericDetail = true
	item.Display.Blocks[0].Rows[0].Blocks = nil
	open := &view.DisplayOpen{Kind: "subsession", CollapseTools: true, Intro: []view.DisplayBlock{{Kind: "field", Label: "Objective", Text: "TASK_GOAL"}, {Kind: "field", Label: "Context", Text: "LONG_CONTEXT"}}}
	d.on(proto.MethodSessionToolView, func(proto.Frame) (any, *proto.Error) { return toolReply("Full title", "CHANGED_FILE", open), nil })
	return item
}

// clickLog scrolls the flat log from its top until text is in the pane and
// clicks the far end of that row; it returns the clicked screen row.
func clickLog(t *testing.T, m *Model, text string) int {
	t.Helper()
	y := scrollLog(t, m, text)
	left, width := m.inspectorContentBounds()
	clickDrain(t, m, left+width-1, y)
	return y
}

// scrollLog wheels the flat log from its top until text is in the pane.
func scrollLog(t *testing.T, m *Model, text string) int {
	t.Helper()
	screen(m) // bounds come from the last frame
	left, _ := m.inspectorContentBounds()
	for range 500 {
		if m.inspector.offset == 0 {
			break
		}
		wheelAt(m, left, 2, false)
	}
	for range 500 {
		if y := paneRowOf(m, text); y > 0 {
			return y
		}
		wheelAt(m, left, 2, true)
	}
	t.Fatalf("%q not in the pane:\n%s", text, screen(m))
	return 0
}

// paneRowOf is the screen row of text inside the pane, or -1.
func paneRowOf(m *Model, text string) int {
	rows := rowsOf(m) // bounds come from the last frame
	left, width := m.inspectorContentBounds()
	for y, row := range rows {
		if y > 0 && strings.Contains(ansi.Cut(row, left, left+width), text) {
			return y
		}
	}
	return -1
}

func TestGenericDetailLazyInspectorAndChild(t *testing.T) {
	for _, task := range []bool{false, true} {
		m, d, tb, script := childSession(t, 160, 40)
		summary := logTool(d)
		summary.ToolSummary = true
		summary.Arguments, summary.Details, summary.Text = nil, nil, "PREVIEW"
		tb.snapshot.Items, tb.dirty = []view.Item{summary}, true
		// Only the enclosing group is explicitly expanded; the card is
		// visible by default and must not fetch on hover.
		tb.expanded, tb.folds = false, map[string]bool{"tool-group:" + summary.ID: true}
		full := logTool(d)
		serveToolDetails(d, full)
		mustContain(t, m, "CARD", "ROW")
		if task {
			script.then(reply(proto.WorkerTranscript{Ended: true, Items: childItems(1)}))
			clickTaskRow(t, m, d)
		} else {
			rect := inspectTarget(t, m, false)
			drain(t, m, m.update(tea.MouseMotionMsg{X: rect.x, Y: rect.y}))
			noQueuedRequest(t, d)
			clickDrain(t, m, rect.x, rect.y)
		}
		if task {
			mustContain(t, m, "Full title", "CHILD_PROMPT", "CHILD_REPLY_0")
			mustNotContain(t, m, "LONG_CONTEXT", "TASK_GOAL", "WRONG_INTRO", "CHANGED_FILE")
		} else {
			fs := queued(d)
			require.That(t, len(fs) == 1 && fs[0].Method == proto.MethodSessionItemChunk, "expected only a raw item read")
			mustContain(t, m, "参数", "RAW_ARG", "输出", "ORIGINAL", "详情", "RAW_DETAILS")
			_, width := m.inspectorContentBounds()
			plain := full
			plain.Display = nil
			mustNotContain(t, m, "PREVIEW")

			want := strings.Join(render.ToolResultRows(plain, m.opts.Theme, width), "\n")
			require.That(t, m.inspectorRows().FullText() == want, "not the native inspector")
			x, _ := m.inspectorContentBounds()
			require.That(t, !m.inspectorPointer(x, 1), "hidden toggle hit")
			clickDrain(t, m, x, 1)
			require.That(t, m.inspectorRows().FullText() == want, "click toggled the template")
		}
		require.That(t, len(m.inspector.targets) == 0, "hidden template targets")
		mustNotContain(t, m, "显示原始内容", "显示视图", "VALIDATION_RESULT")
		noQueuedRequest(t, d)
	}
}

func TestChildLogHeader(t *testing.T) {
	for _, tc := range []struct {
		name, first string
	}{
		{"missing", "TASK_GOAL"},
		{"partial", "CHILD_PROMPT"},
		{"complete", "CHILD_PROMPT"},
		{"nonflat", "TASK_GOAL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d, tb, script := childSession(t, 160, 40)
			item := taskDetailFixture()
			open := &view.DisplayOpen{Kind: "subsession", CollapseTools: tc.name != "nonflat", Intro: []view.DisplayBlock{{Kind: "field", Label: "Objective", Text: "TASK_GOAL"}}}
			d.on(proto.MethodSessionToolView, func(proto.Frame) (any, *proto.Error) { return toolReply("Full title", "CHANGED_FILE", open), nil })
			if err := json.Unmarshal([]byte(`{"header":[{"kind":"field","label":"Model","text":"PLUGIN_MODEL"},{"kind":"text","text":"PLUGIN_LEVEL"}]}`), open); err != nil {
				t.Fatal(err)
			}
			tb.snapshot.Items, tb.dirty = []view.Item{item}, true
			if tc.name == "missing" {
				script.then(unavailable(proto.WorkerTranscriptMissing))
			} else {
				script.then(reply(proto.WorkerTranscript{Ended: true, Incomplete: tc.name == "partial", Items: childItems(1)}))
			}
			clickTaskRow(t, m, d)
			model, level := paneRowOf(m, "PLUGIN_MODEL"), paneRowOf(m, "PLUGIN_LEVEL")
			require.That(t, model > 0 && model < level && level < paneRowOf(m, tc.first), screen(m))
			text := ansi.Strip(m.inspectorRows().FullText())
			require.That(t, strings.Count(text, "PLUGIN_MODEL") == 1 && strings.Count(text, "PLUGIN_LEVEL") == 1, text)
			if tc.name == "partial" || tc.name == "complete" {
				mustContain(t, m, "CHILD_PROMPT")
				mustNotContain(t, m, "TASK_GOAL", "LONG_CONTEXT")
			}
		})
	}
}

func TestChildLogOrderedLiveAndReadOnly(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 25)
	tb.snapshot.Items, tb.dirty, tb.thinking = []view.Item{logTool(d)}, true, false
	items := []view.Item{
		{Role: "user", Text: `{"objective":"TASK_GOAL","n":9007199254740993}`},
		{Role: "thinking", Text: "first thought"},
		{Role: "assistant", Thinking: "next thought", Text: "starting"},
		{Role: "tool", ToolName: "\x1b[31mcheck\u202e", Running: true, Arguments: []byte(`{"a":[1,2]}`), Text: `{"partial":`},
		{Role: "bash", ToolHint: "ls -la", HasResult: true, Text: "OK"},
		{Role: "toolResult", ToolName: "result", Error: true, Text: "\x1b[2Jerror\x00", Details: []byte(`{"bad":true}`)},
		{Role: "assistant", Text: strings.Repeat("长", 700) + "TAIL"},
	}
	script.then(reply(proto.WorkerTranscript{Revision: 1, Items: items, Busy: true, Model: "provider/HIDDEN_MODEL"}))
	clickTaskRow(t, m, d)
	mustContain(t, m, "Full title", "TAIL")
	mustNotContain(t, m, "只读 ·", "滚轮 · esc", "HIDDEN_MODEL")
	for _, name := range []string{"check", "bash", "result"} {
		clickLog(t, m, name)
	}
	rows := m.inspectorRows()
	text := ansi.Strip(rows.FullText())
	require.That(t, rows == m.inspectorRows() && strings.Count(text, "TASK_GOAL") == 1 && strings.Count(text, "长") == 700, text)
	for _, unwanted := range []string{"LONG_CONTEXT", "HIDDEN_MODEL", "CHANGED_FILE", "Full title", "\u202e", "\x00", "╭", "╰"} {
		require.That(t, !strings.Contains(text, unwanted), unwanted)
	}
	require.That(t, !strings.Contains(rows.FullText(), "\x1b[2J"), "terminal escape leaked")
	require.That(t, strings.Count(text, "⌄") == 3 && !strings.Contains(text, "›"), text)
	_, width := m.inspectorContentBounds()
	for i := range rows.LineCount() {
		require.That(t, ansi.StringWidth(rows.Line(i)) <= width, rows.Line(i))
	}
	for _, part := range []string{"{\n  \"objective\": \"TASK_GOAL\",\n  \"n\": 9007199254740993\n}", "first thought", "next thought", "starting", "check · 运行中", "参数\n{\n  \"a\": [\n    1,\n    2\n  ]\n}", `{"partial":`, "bash", "ls -la", "OK", "result · 失败", "输出\nerror", "详情\n{\n  \"bad\": true\n}", "TAIL"} {
		_, rest, ok := strings.Cut(text, part)
		require.That(t, ok, part, text)
		text = rest
	}
	x, _ := m.inspectorContentBounds()
	move(m, x+3, 5)
	press(t, m, key(tea.KeyEnd, tea.ModCtrl))
	wheelAt(m, x+3, 5, false)
	before := m.inspector.offset
	require.That(t, before > 0 && !m.inspector.child.follow)
	items[3].Running, items[3].HasResult, items[3].Text = false, true, `{"final":2}`
	items = append(items, view.Item{Role: "assistant", Text: "LIVE_UPDATE"})
	script.then(reply(proto.WorkerTranscript{Revision: 2, Items: items, Busy: true}))
	pollPage(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	text = ansi.Strip(m.inspectorRows().FullText())
	require.That(t, m.inspector.offset == before && strings.Contains(text, "\n  \"final\": 2\n") && !strings.Contains(text, "partial"), text)
	press(t, m, key(tea.KeyPgUp), key('h', tea.ModAlt), key('o', tea.ModCtrl))
	require.That(t, m.inspector.offset < before && !strings.Contains(m.inspectorRows().FullText(), "thought") && !tb.thinking && tb.expanded)
	press(t, m, key(tea.KeyEnd, tea.ModCtrl))
	mustContain(t, m, "LIVE_UPDATE")
	script.then(reply(proto.WorkerTranscript{Revision: 3, Items: append(items, view.Item{Role: "assistant", Text: "FINISHED"}), Ended: true, Status: "completed"}))
	pollPage(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	mustContain(t, m, "FINISHED")
	mustNotContain(t, m, "completed")
	require.That(t, m.ensureChildPoll() == nil)
	noQueuedRequest(t, d)
}

func TestChildLogProjectedMessages(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	tb.snapshot.Items, tb.dirty = []view.Item{logTool(d)}, true
	project := func(text string) *view.ToolDisplay {
		return &view.ToolDisplay{Plugin: "example", Detail: []view.DisplayBlock{{Kind: "text", Text: text}}}
	}
	items := []view.Item{
		{ID: "u", Role: "user", Text: "RAW_REQUEST", Display: project("REQUEST_VIEW")},
		{ID: "a", Role: "assistant", Text: "RAW_RESULT", Thinking: "THOUGHT", Error: true, Display: project("RESULT_VIEW")},
		{Role: "assistant", Text: "UNMATCHED", Display: &view.ToolDisplay{Plugin: "example"}},
	}
	script.then(reply(proto.WorkerTranscript{Revision: 1, Items: items, Busy: true}))
	clickTaskRow(t, m, d)
	mustContain(t, m, "REQUEST_VIEW", "RESULT_VIEW", "THOUGHT", "失败", "UNMATCHED")
	mustNotContain(t, m, "RAW_REQUEST", "RAW_RESULT")
	clickLog(t, m, "› 原文")
	mustContain(t, m, "RAW_REQUEST")
	mustNotContain(t, m, "RAW_RESULT")
	clickLog(t, m, "› 原文")
	mustContain(t, m, "RAW_REQUEST", "RAW_RESULT")
	clickLog(t, m, "⌄ 原文")
	noQueuedRequest(t, d)
	items[1].Display = project("UPDATED_VIEW")
	script.then(reply(proto.WorkerTranscript{Revision: 2, Items: items, Busy: true}))
	pollPage(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	mustContain(t, m, "UPDATED_VIEW", "RAW_RESULT")
	mustNotContain(t, m, "RESULT_VIEW", "RAW_REQUEST")
	noQueuedRequest(t, d)
}

func TestChildLogPluginProjectionWithoutToolFolds(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	tb.snapshot.Items, tb.dirty = []view.Item{taskDetailFixture()}, true
	row := view.DisplayRow{Collapsed: true, Spans: []view.PluginSpan{{Text: "Summary"}},
		Blocks: []view.DisplayBlock{{Kind: "text", Text: "RESULT_DETAIL"}}}
	projected := &view.ToolDisplay{Plugin: "example", Detail: []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{row}}}}
	items := []view.Item{
		{Role: "user", Text: "ORIGINAL_PROMPT", Display: &view.ToolDisplay{Detail: []view.DisplayBlock{{Kind: "text", Text: "PROMPT_VIEW"}}}},
		{Role: "assistant", Text: "ORIGINAL_MESSAGE", Display: projected},
		{ID: "check-1", Role: "toolResult", ToolName: "check", HasResult: true, Text: "VISIBLE_OUTPUT"},
	}
	script.then(reply(proto.WorkerTranscript{Revision: 1, Items: items, Ended: true}))
	clickTaskRow(t, m, d)
	mustContain(t, m, "PROMPT_VIEW", "› Summary", "› 原文")
	mustNotContain(t, m, "ORIGINAL_PROMPT", "RESULT_DETAIL", "ORIGINAL_MESSAGE", "VISIBLE_OUTPUT", "› ✓ check")
	left, _ := m.inspectorContentBounds()
	move(m, left+4, 5)
	press(t, m, key('o', tea.ModCtrl))
	mustContain(t, m, "VISIBLE_OUTPUT")
	clickLog(t, m, "› 原文")
	mustContain(t, m, "ORIGINAL_PROMPT")
	clickLog(t, m, "› Summary")
	mustContain(t, m, "RESULT_DETAIL")
	mustNotContain(t, m, "ORIGINAL_MESSAGE")
	clickLog(t, m, "› 原文")
	mustContain(t, m, "RESULT_DETAIL", "ORIGINAL_MESSAGE", "VISIBLE_OUTPUT")
	rect := paneToolButton(t, m)
	clickCell(m, rect.x, rect.y)
	mustContain(t, m, "← 返回 · ", "VISIBLE_OUTPUT")
	press(t, m, key(tea.KeyEscape))
	mustContain(t, m, "RESULT_DETAIL", "ORIGINAL_MESSAGE", "VISIBLE_OUTPUT")
	noQueuedRequest(t, d)
}

func TestChildLogLiveMessage(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	tb.snapshot.Items, tb.dirty = []view.Item{logTool(d)}, true
	row := view.DisplayRow{Spans: []view.PluginSpan{{Text: "Live"}}, Timer: &view.DisplayTimer{StartedAt: 1000}}
	items := []view.Item{{Role: "assistant", Display: &view.ToolDisplay{Detail: []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{row}}}}}}
	script.then(reply(proto.WorkerTranscript{Revision: 1, Items: items, Ended: true}))
	clickTaskRow(t, m, d)
	mustContain(t, m, "Live")
	w := m.inspector.child
	second := w.log[0].page.LiveSecond
	require.That(t, m.inspector.liveTimer() && second > 0, "log lost its live timer")
	// Age both caches without sleeping or polling for another revision.
	w.logSecond, w.log[0].page.LiveSecond = 1, 1
	m.inspectorRows()
	require.That(t, w.log[0].page.LiveSecond >= second && m.inspector.liveSecond == w.log[0].page.LiveSecond, "stale timer")
}

func TestChildLogBoundedToolPreview(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	tb.snapshot.Items, tb.dirty = []view.Item{logTool(d)}, true
	args := `{"padding":"` + strings.Repeat("x", 16<<10) + `","command":"LATE_COMMAND"}`
	items := []view.Item{{Role: "tool", ToolName: "check", Arguments: []byte(args), HasResult: true,
		Text: "\x1b[31mFIRST\x1b[m\nSECOND", Details: []byte(`"FULL_DETAILS"`)}}
	script.then(reply(proto.WorkerTranscript{Revision: 1, Items: items, Ended: true}))
	clickTaskRow(t, m, d)
	mustContain(t, m, "› ✓ check  FIRST")
	mustNotContain(t, m, "SECOND", "LATE_COMMAND", "FULL_DETAILS")
	clickLog(t, m, "› ✓ check")
	body := ansi.Strip(m.inspectorRows().FullText())
	for _, want := range []string{"LATE_COMMAND", "FIRST\nSECOND", "FULL_DETAILS"} {
		require.That(t, strings.Contains(body, want), want)
	}
}

func TestChildLogFoldIdentityAndDeclaration(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 40)
	tb.snapshot.Items, tb.dirty = []view.Item{logTool(d)}, true
	items := []view.Item{
		{Role: "user", Text: "GOAL"},
		{Role: "tool", ToolName: "run", Arguments: []byte(`{"command":"go test"}`), Text: "RUN_RESULT", HasResult: true},
		{Role: "tool", ToolName: "read", Arguments: []byte(`{"path":"main.go"}`), Text: "READ_RESULT", HasResult: true},
	}
	script.then(reply(proto.WorkerTranscript{Revision: 1, Items: items, Busy: true}))
	clickTaskRow(t, m, d)
	mustContain(t, m, "› ✓ run  go test", "› ✓ read  main.go")
	mustNotContain(t, m, "RUN_RESULT", "READ_RESULT")
	left, width := m.inspectorContentBounds()
	y := paneRowOf(m, "› ✓ run")
	text, _ := selectionDrag(t, m, left, y, left+width-1, y)
	require.That(t, strings.Contains(text, "run  go test"), text)
	mustNotContain(t, m, "RUN_RESULT")
	clickLog(t, m, "› ✓ run")
	move(m, left, y)
	press(t, m, key('o', tea.ModCtrl))
	mustContain(t, m, "⌄ ✓ run", "RUN_RESULT", "› ✓ read")
	mustNotContain(t, m, "READ_RESULT")
	require.That(t, tb.expanded, "main tool toggle changed")
	noQueuedRequest(t, d)
	script.then(reply(proto.WorkerTranscript{Revision: 2, Items: items[1:], Omitted: 1, Busy: true}))
	pollPage(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	mustContain(t, m, "⌄ ✓ run", "RUN_RESULT", "› ✓ read")
	mustNotContain(t, m, "READ_RESULT")
	// Updating the card must not reset the open log's per-entry folds.
	tb.snapshot.Items, tb.dirty = []view.Item{logTool(d)}, true
	drain(t, m, m.syncNamedTool())
	onlyToolView(t, d, tb, "t", "target-0")
	mustContain(t, m, "⌄ ✓ run", "RUN_RESULT", "› ✓ read")
	mustNotContain(t, m, "READ_RESULT")
}

func TestChildLogFoldRows(t *testing.T) {
	for _, width := range []int{160, 50} {
		t.Run(itoa(width), func(t *testing.T) {
			m, d, tb, script := childSession(t, width, 20)
			tb.snapshot.Items, tb.dirty = []view.Item{logTool(d)}, true
			long := strings.Repeat("x", 200) + "HINT_END"
			items := []view.Item{
				{ID: "u", Role: "user", Text: "GOAL"},
				{ID: "fill", Role: "assistant", Text: strings.Repeat("FILLER\n", 30)},
				{ID: "t1", Role: "tool", ToolName: "ask_question", Running: true, Arguments: []byte(`{"q":"PICK"}`)},
				{ID: "t2", Role: "tool", ToolName: "read", HasResult: true},
				{ID: "t3", Role: "bash", ToolHint: "go test " + long, HasResult: true, Error: true, Text: "FAIL_ONE\nFAIL_TWO", Details: []byte(`{"bad":true}`)},
				{ID: "a", Role: "assistant", Text: "REPLY"},
			}
			script.then(reply(proto.WorkerTranscript{Revision: 1, Items: items, Busy: true}))
			clickTaskRow(t, m, d)
			mustContain(t, m, "› ○ ask_question  等待输出…", "  ✓ read", "› ✗ bash  go test xxx", "REPLY")
			rows := m.inspectorRows()
			text := ansi.Strip(rows.FullText())
			for _, hidden := range []string{"PICK", "FAIL_ONE", "HINT_END", "参数", `"bad"`, "› ✓ read"} {
				require.That(t, !strings.Contains(text, hidden), hidden, text)
			}
			_, inner := m.inspectorContentBounds()
			for i := range rows.LineCount() {
				require.That(t, ansi.StringWidth(rows.Line(i)) <= inner, rows.Line(i))
			}
			require.That(t, strings.Contains(text, "› ✗ bash  go test xxx") && strings.Contains(text, "…\n"), text)
			// Clicking a live, followed log keeps the clicked header in place.
			y := paneRowOf(m, "› ○ ask_question")
			require.That(t, y > 0 && m.inspector.offset > 0, screen(m))
			left, _ := m.inspectorContentBounds()
			require.That(t, m.inspectorPointer(left+inner-1, y), "no hand on a header")
			clickDrain(t, m, left+inner-1, y)
			require.That(t, paneRowOf(m, "⌄ ○ ask_question") == y, screen(m))
			mustContain(t, m, "参数", `"q": "PICK"`)
			// Nothing to show: no arrow, no hand, no change.
			readY := scrollLog(t, m, "  ✓ read")
			require.That(t, readY > 0 && !m.inspectorPointer(left+inner-1, readY), screen(m))
			before := m.inspectorRows().FullText()
			clickDrain(t, m, left+inner-1, readY)
			require.That(t, m.inspectorRows().FullText() == before, "empty row toggled")
			// Rows open independently.
			clickLog(t, m, "› ✗ bash")
			text = ansi.Strip(m.inspectorRows().FullText())
			require.That(t, strings.Contains(text, "FAIL_ONE\nFAIL_TWO\n详情\n{\n  \"bad\": true\n}") && strings.Contains(text, "HINT_END") && strings.Contains(text, `"q": "PICK"`), text)
			clickLog(t, m, "⌄ ○ ask_question")
			text = ansi.Strip(m.inspectorRows().FullText())
			require.That(t, !strings.Contains(text, "PICK") && strings.Contains(text, "FAIL_ONE\nFAIL_TWO"), text)
			clickLog(t, m, "› ○ ask_question")
			require.That(t, len(m.inspector.targets) == 0, "template targets")
			noQueuedRequest(t, d)
			// The same tool gains its result and stays open.
			items[2].Running, items[2].HasResult, items[2].Text = false, true, "ANSWER"
			script.then(reply(proto.WorkerTranscript{Revision: 2, Items: items, Busy: true}))
			pollPage(t, m)
			expect(t, d, proto.MethodSessionWorkerTranscript, nil)
			text = ansi.Strip(m.inspectorRows().FullText())
			require.That(t, strings.Contains(text, "⌄ ✓ ask_question") && strings.Contains(text, "输出\nANSWER") && strings.Contains(text, "FAIL_TWO"), text)
			noQueuedRequest(t, d)
		})
	}
}

func TestChildLogFallbackAndIncomplete(t *testing.T) {
	for _, tc := range []string{"other source", "missing", "empty", "partial", "stopped"} {
		t.Run(tc, func(t *testing.T) {
			m, d, tb, script := childSession(t, 160, 40)
			item := logTool(d)
			row := &view.DisplayRow{Blocks: []view.DisplayBlock{{Kind: "text", Text: "CHANGED_FILE\nVALIDATION_RESULT\n\"step\": \"check\""}}}
			row.Blocks = append(row.Blocks, view.DisplayBlock{Kind: "list", Rows: []view.DisplayRow{
				{Collapsed: true, Spans: []view.PluginSpan{{Text: "✓ "}, {Text: "read"}}, Hint: []view.PluginSpan{{Text: "PREVIEW"}}, Blocks: []view.DisplayBlock{{Kind: "text", Text: "  ACT_ONE\nACT_TWO"}}},
				{Collapsed: true, Spans: []view.PluginSpan{{Text: "• "}, {Text: "idle"}}},
				{Spans: []view.PluginSpan{{Text: "Ordinary"}}, Blocks: []view.DisplayBlock{{Kind: "text", Text: "PLAIN_BODY"}}},
			}})
			if tc != "stopped" {
				open := &view.DisplayOpen{Kind: "subsession", CollapseTools: true, Header: row.Blocks, Intro: []view.DisplayBlock{{Kind: "text", Text: "TASK_GOAL"}}}
				d.on(proto.MethodSessionToolView, func(proto.Frame) (any, *proto.Error) { return toolReply("Full title", "Report", open), nil })
			}
			switch tc {
			case "other source":
				item.Source = "archive"
			case "missing":
				script.then(unavailable(proto.WorkerTranscriptMissing))
			case "empty":
				script.then(reply(proto.WorkerTranscript{Ended: true}))
			case "partial":
				script.then(reply(proto.WorkerTranscript{Items: childItems(1), Omitted: 3, Incomplete: true, Ended: true, Status: "failed", Error: "CRASH"}))
			case "stopped":
				script.then(reply(proto.WorkerTranscript{Revision: 1, Items: []view.Item{{Role: "tool", Running: true, Arguments: []byte(`"[1,2]"`)}}})).
					then(reply(proto.WorkerTranscript{Revision: 1, Unchanged: true, Ended: true}))
			}
			tb.snapshot.Items, tb.dirty = []view.Item{item}, true
			x, y := taskRowCell(t, m)
			clickDrain(t, m, x, y)
			onlyToolView(t, d, tb, item.ID, "target-0")
			press(t, m, key(tea.KeyF8))
			if tc != "other source" {
				onlyRecording(t, d, tb, item.ToolID, 0, 0)
			}
			if tc == "stopped" {
				require.That(t, paneRowOf(m, "› ○ tool  等待输出…") > 0 && paneRowOf(m, "运行中") < 0, screen(m))
				clickLog(t, m, "› ○ tool")
				require.That(t, paneRowOf(m, "⌄ ○ tool · 运行中") > 0, screen(m))
				pollPage(t, m)
				expect(t, d, proto.MethodSessionWorkerTranscript, nil)
				require.That(t, paneRowOf(m, "⌄ – tool · 没有结果（已中断）") > 0, screen(m))
				require.That(t, strings.Contains(ansi.Strip(m.inspectorRows().FullText()), "[\n  1,\n  2\n]"))
			} else {
				mustContain(t, m, "CHANGED_FILE", "VALIDATION_RESULT", `"step": "check"`)
				// Saved activities: one row each, the detail behind a click.
				text := ansi.Strip(m.inspectorRows().FullText()) + "\n"
				require.That(t, strings.Contains(text, "› ✓ read  PREVIEW\n") && strings.Contains(text, "Ordinary\nPLAIN_BODY\n") && strings.Contains(text, "\n  • idle\n") &&
					!strings.Contains(text, "ACT_ONE\n"), text)
				idle := clickLog(t, m, "  • idle")
				left, width := m.inspectorContentBounds()
				require.That(t, !m.inspectorPointer(left+width-1, idle) && ansi.Strip(m.inspectorRows().FullText())+"\n" == text, "idle row toggled")
				clickLog(t, m, "› ✓ read")
				text = ansi.Strip(m.inspectorRows().FullText()) + "\n"
				require.That(t, strings.Contains(text, "⌄ ✓ read\n  ACT_ONE\nACT_TWO\n") && strings.Contains(text, "\n  • idle\n"), text)
			}
			if tc == "partial" {
				mustContain(t, m, "CHILD_PROMPT", "已省略较早的 3 项内容", "记录不完整 · failed", "CRASH")
				mustNotContain(t, m, "LONG_CONTEXT", "TASK_GOAL")
			} else {
				mustContain(t, m, "TASK_GOAL")
			}
			mustNotContain(t, m, "› Report", "WRONG_INTRO", "简要详情 ·")
			require.That(t, m.ensureChildPoll() == nil && len(m.inspector.targets) == 0)
			noQueuedRequest(t, d)
		})
	}
}
