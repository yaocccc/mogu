package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

func logTool() view.Item {
	item := taskDetailFixture()
	item.Display.GenericDetail = true
	item.Display.Blocks[0].Rows[0].Blocks = nil
	row := &item.Display.Detail[0].Blocks[0].Rows[1]
	row.Open.Intro = append(row.Open.Intro, view.DisplayBlock{Kind: "field", Label: "Context", Text: "LONG_CONTEXT"})
	row.Blocks[0].Collapsed = true
	row.Blocks = append(row.Blocks, view.DisplayBlock{Kind: "field", Label: "Activity", Spans: []view.PluginSpan{{Text: `{"step":"check"}`}}})
	return item
}

func TestGenericDetailLazyInspectorAndChild(t *testing.T) {
	for _, task := range []bool{false, true} {
		m, d, tb, script := childSession(t, 160, 40)
		summary := logTool()
		summary.ToolSummary, summary.ID, summary.Display.Detail = true, "", nil
		summary.Arguments, summary.Details, summary.Text = nil, nil, "PREVIEW"
		tb.snapshot.Items, tb.dirty = []view.Item{summary}, true
		// Only the enclosing group is explicitly expanded; the card is
		// visible by default and must not fetch on hover.
		tb.expanded, tb.folds = false, map[string]bool{"tool-group:" + markerID(0): true}
		full := logTool()
		serveToolDetails(d, full)
		mustContain(t, m, "CARD", "ROW")
		if task {
			script.then(reply(proto.WorkerTranscript{Ended: true, Items: childItems(1)}))
			clickTaskRow(t, m)
		} else {
			rect := inspectTarget(t, m, false)
			drain(t, m, m.update(tea.MouseMotionMsg{X: rect.x, Y: rect.y}))
			noQueuedRequest(t, d)
			clickDrain(t, m, rect.x, rect.y)
		}
		expect(t, d, proto.MethodSessionItemChunk, nil)
		if task {
			expect(t, d, proto.MethodSessionWorkerTranscript, nil)
			mustContain(t, m, "Full title", "CHILD_PROMPT", "CHILD_REPLY_0")
			mustNotContain(t, m, "LONG_CONTEXT", "TASK_GOAL", "WRONG_INTRO", "CHANGED_FILE")
		} else {
			mustContain(t, m, "参数", "RAW_ARG", "输出", "ORIGINAL", "详情", "RAW_DETAILS")
			_, width := m.inspectorContentBounds()
			plain := full
			plain.Display = nil
			want := strings.Join(render.ToolResultRows(plain, m.opts.Theme, width), "\n")
			require.That(t, m.inspectorRows().FullText() == want, "not the native inspector")
			x, _ := m.inspectorContentBounds()
			require.That(t, !m.inspectorPointer(x, 1), "hidden toggle hit")
			clickDrain(t, m, x, 1)
			require.That(t, !m.inspector.raw && m.inspectorRows().FullText() == want, "click toggled the template")
		}
		require.That(t, len(m.inspector.targets) == 0, "hidden template targets")
		mustNotContain(t, m, "显示原始内容", "显示视图", "PREVIEW", "VALIDATION_RESULT")
		noQueuedRequest(t, d)
	}
}

func TestChildLogOrderedLiveAndReadOnly(t *testing.T) {
	m, d, tb, script := childSession(t, 160, 25)
	tb.snapshot.Items, tb.dirty, tb.thinking = []view.Item{logTool()}, true, false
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
	clickTaskRow(t, m)
	expect(t, d, proto.MethodSessionWorkerTranscript, nil)
	mustContain(t, m, "Full title", "TAIL")
	mustNotContain(t, m, "只读 ·", "滚轮 · esc", "HIDDEN_MODEL")
	rows := m.inspectorRows()
	text := ansi.Strip(rows.FullText())
	require.That(t, rows == m.inspectorRows() && strings.Count(text, "TASK_GOAL") == 1 && strings.Count(text, "长") == 700, text)
	for _, unwanted := range []string{"LONG_CONTEXT", "HIDDEN_MODEL", "CHANGED_FILE", "Full title", "\u202e", "\x00", "╭", "╰"} {
		require.That(t, !strings.Contains(text, unwanted), unwanted)
	}
	require.That(t, !strings.Contains(rows.FullText(), "\x1b[2J"), "terminal escape leaked")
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
}

func TestChildLogFallbackAndIncomplete(t *testing.T) {
	for _, tc := range []string{"sealed", "missing", "empty", "partial", "stopped"} {
		t.Run(tc, func(t *testing.T) {
			m, d, tb, script := childSession(t, 160, 40)
			item := logTool()
			switch tc {
			case "sealed":
				item.SegmentID = "archive"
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
			clickTaskRow(t, m)
			if tc != "sealed" {
				expect(t, d, proto.MethodSessionWorkerTranscript, nil)
			}
			if tc == "stopped" {
				mustContain(t, m, "运行中")
				pollPage(t, m)
				expect(t, d, proto.MethodSessionWorkerTranscript, nil)
				mustContain(t, m, "已中断")
				require.That(t, strings.Contains(ansi.Strip(m.inspectorRows().FullText()), "[\n  1,\n  2\n]"))
			} else {
				mustContain(t, m, "CHANGED_FILE", "VALIDATION_RESULT", `"step": "check"`)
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
