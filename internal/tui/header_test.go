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

func TestMessageHeaderResponsive(t *testing.T) {
	m, d := wideFixture(t)
	focusAstra(t, m, d)
	const title = "项目计划 🚀 review"
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Cwd = "/p"
		meta.Title = "项目计划\n🚀 \x1b[31mreview"
		tokens := 101700
		meta.Stats.ContextTokens = &tokens
		meta.Git = &view.GitStatus{Branch: "main"}
	})
	for _, tc := range []struct {
		width              int
		project, fullTitle bool
	}{
		{80, true, true},
		{51, true, true},
		{46, true, true},
		{45, false, true},
		{44, false, true},
		{34, false, false},
		{30, false, false},
	} {
		m.update(tea.WindowSizeMsg{Width: tc.width, Height: 24})
		rowsFit(t, m)
		rows := rowsOf(m)
		header := rows[0]
		require.That(t, strings.HasPrefix(strings.TrimSpace(header), "◫") && strings.Contains(header, render.Variant(tc.width == 30, "项…", "项目")) && strings.HasSuffix(strings.TrimSpace(header), " 10.2%   main  "), header)
		require.That(t, strings.Contains(header, " p ›") == tc.project && !strings.Contains(header, "101.7K") && strings.Contains(header, title) == tc.fullTitle, header)
		require.That(t, strings.TrimSpace(rows[1]) == "" && strings.TrimSpace(rows[2]) != "", rows[:3])
		if tc.project {
			require.That(t, strings.Contains(header, title+" p ›"), header)
		}
		x, y := cellOf(t, m, "›")
		require.That(t, y == 0, header)
		wantShape(t, m, x, y, pointerHand, "session actions")
		x, y = cellOf(t, m, "10.2%")
		wantShape(t, m, x, y, pointerHand, "context percentage")
		x, y = cellOf(t, m, " main")
		wantShape(t, m, x-1, y, pointerText, "separator")
		wantShape(t, m, x, y, pointerHand, "branch icon")
		wantShape(t, m, x+5, y, pointerHand, "branch name")
	}
	m.update(tea.WindowSizeMsg{Width: 80, Height: 7})
	rowsFit(t, m)
	require.That(t, strings.Contains(rowsOf(m)[0], title), rowsOf(m))
	clickAt(t, m, 1, 0)
	rowsFit(t, m)
	require.That(t, m.lay.fullSide, "compact sidebar did not open")
}

func TestHeaderSessionSummary(t *testing.T) {
	m, d := wideFixture(t)
	tb := focusAstra(t, m, d)
	tb.editor.SetValue("draft")
	patchMeta(t, m, "a", func(meta *proto.SessionMeta) {
		meta.Stats.ContextTokens = new(101700)
		meta.Git = &view.GitStatus{Branch: "main", LinesKnown: true, AddedLines: 10, DeletedLines: 12}
	})
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(tb.snapshot.Revision, "header notes"), nil))
	drain(t, m, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Widgets: summaryWidgets()}))
	for _, width := range []int{120, 300, 34} {
		m.update(tea.WindowSizeMsg{Width: width, Height: 36})
		rowsFit(t, m)
		row := rowsOf(m)[0]
		col := ansi.Cut(row, m.lay.paneX, m.lay.paneX+m.lay.paneW)
		want := " 10.2%   main +10-12   "
		require.Thatf(t, strings.HasSuffix(col, want), "width %d: %q", width, col)
		git, _ := cellOf(t, m, " main")
		x, y := cellOf(t, m, "")
		for _, gap := range []int{git - 2, git - 1, x - 2} {
			wantShape(t, m, gap, y, pointerText, "stats gap")
			clickAt(t, m, gap, y)
			require.That(t, m.top() == nil)
		}
		wantShape(t, m, git-3, y, pointerHand, "context percent")
		wantShape(t, m, x-3, y, pointerHand, "Git counts")
		clickAt(t, m, x-3, y)
		clickAt(t, m, x, y+1)
		require.That(t, m.top() == nil)
		clickAt(t, m, git-3, y)
		mustContain(t, m, "上下文用量")
		press(t, m, key(tea.KeyEsc))
		noQueuedRequest(t, d)
		before := m.lay
		for _, col := range []int{x - 1, x, x + 1} {
			wantShape(t, m, col, y, pointerHand, "summary")
			clickAt(t, m, col, y)
			summaryRequest(t, d, "a", 0)
			mustContain(t, m, "Notes", "header notes")
			mustNotContain(t, m, "会话摘要")
			rows := rowsOf(m)
			l := m.lay
			require.That(t, rows[0] == row && l.mainX == before.mainX && l.mainW == before.mainW &&
				l.sideW == before.sideW && l.bodyHeight == before.bodyHeight && l.editorTop == before.editorTop)
			end := l.paneX + l.paneW
			top := ansi.Cut(rows[1], l.paneX, end)
			_, edge, ok := strings.Cut(top, "╭")
			w := ansi.StringWidth(edge) + 1
			require.That(t, ok && w == min(36, l.mainW) && edge == strings.Repeat("─", w-2)+"╮", top)
			require.That(t, strings.Contains(rows[2], "Notes") && strings.Contains(rows[4], "header notes") &&
				ansi.Cut(rows[5], end-1, end) == "╯", rows[1:6])
			clickAt(t, m, col, y)
			mustNotContain(t, m, "会话摘要", "header notes")
			require.That(t, m.top() == nil && tb.editor.Value() == "draft")
			noQueuedRequest(t, d)
		}
	}
}

func TestHeaderSummaryAvailability(t *testing.T) {
	m, d := wideFixture(t)
	drain(t, m, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Widgets: summaryWidgets()}))
	mustContain(t, m, "")
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Meta.Stats.ContextTokens = new(1234)
	tb.snapshot.Meta.Model.ContextWindow = 0
	header := rowsOf(m)[0]
	require.That(t, strings.HasSuffix(header, " 上下文   "), header)
	x, y := cellOf(t, m, "")
	wantShape(t, m, x-2, y, pointerText, "no Git")
	clickAt(t, m, x-2, y)
	require.That(t, m.top() == nil)
	wantShape(t, m, x-1, y, pointerHand, "summary padding")
	hidden := func() {
		t.Helper()
		header := rowsOf(m)[0]
		require.That(t, strings.HasSuffix(header, " 上下文") && !strings.Contains(header, "") && m.lay.summaryStat == (hitRect{}), header)
	}
	tb.ready = false
	mustContain(t, m, "")
	toggleSummary(t, m)
	mustContain(t, m, "当前会话暂无摘要")
	noQueuedRequest(t, d)
	toggleSummary(t, m)
	tb.ready = true
	// Only plugins can provide a summary inside a child.
	tb.snapshot.Meta.DelegatedBy = "owner"
	for _, widgets := range [][]proto.PluginWidget{{{Kind: "summary", ID: "bad id", Title: "Invalid"}}, {}} {
		drain(t, m, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Widgets: widgets}))
		hidden()
	}
	// Context now occupies all three former summary cells.
	for _, col := range []int{x - 1, x, x + 1} {
		clickAt(t, m, col, y)
		mustContain(t, m, "上下文用量", "1234")
		press(t, m, key(tea.KeyEsc))
	}
	noQueuedRequest(t, d)
}

func TestHeaderSummaryCompact(t *testing.T) {
	m, d := wideFixture(t)
	tb := focusAstra(t, m, d)
	tb.snapshot.Meta.Stats.ContextTokens = new(101700)
	tb.snapshot.Meta.Git = &view.GitStatus{Branch: "main", LinesKnown: true, AddedLines: 10, DeletedLines: 12}
	drain(t, m, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Widgets: summaryWidgets()}))
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(tb.snapshot.Revision, "notes"), nil))
	for _, tc := range []struct {
		width int
		want  string
	}{
		{33, " 10.2%   main   "},
		{26, " 10.2%   ma…   "},
		{14, " 10.2%   "},
		{13, " 10.2%  "},
		{7, "◫   "},
		{6, "◫   "},
		{5, "◫  "},
		{4, "◫ "},
	} {
		m.update(tea.WindowSizeMsg{Width: tc.width, Height: 24})
		header := rowsOf(m)[0]
		require.That(t, ansi.StringWidth(header) == tc.width && strings.HasSuffix(header, tc.want), header)
		wantShape(t, m, tc.width-1, 0, pointerHand, "summary edge")
		clickAt(t, m, tc.width-1, 0)
		summaryRequest(t, d, "a", 0)
		checkGeometry(t, m, tc.width, 24)
		rows := rowsOf(m)
		require.That(t, rows[0] == header && strings.Contains(rows[1], "╭"), rows[:2])
		clickAt(t, m, tc.width-1, 0)
		require.That(t, m.top() == nil && !strings.Contains(rowsOf(m)[1], "╭"))
		noQueuedRequest(t, d)
	}
}

func TestHeaderSummaryFullscreenInspector(t *testing.T) {
	m, d := wideFixture(t)
	tb := focusLive(t, m, d, "a")
	tb.snapshot.Items = []view.Item{writeTool()}
	tb.expanded, tb.dirty = true, true
	drain(t, m, event(m, proto.EventPluginsChanged, proto.PluginsChanged{Widgets: summaryWidgets()}))
	m.update(tea.WindowSizeMsg{Width: 55, Height: 24})
	mustContain(t, m, "")
	rect := inspectTarget(t, m, false)
	move(m, rect.x, rect.y)
	clickAt(t, m, rect.x, rect.y)
	mustNotContain(t, m, "")
	require.That(t, m.inspectorFullscreen() && m.lay.summaryStat == (hitRect{}))
	press(t, m, key(tea.KeyEsc))
	mustContain(t, m, "")
}

func TestMessageHeaderNoActions(t *testing.T) {
	m, _ := wideFixture(t)
	m.cur.explicit = true
	m.cur.editor.SetValue("draft")
	rowsFit(t, m)
	m.openSessionActions(m.cur)
	require.That(t, m.lay.sessionActions == (hitRect{}) && m.top() == nil)
}

func TestMessageHeaderActions(t *testing.T) {
	m, d, tb := wideLiveFixture(t)
	tb.editor.SetValue("draft")
	const label = "Title a project ›"
	for _, tc := range []struct {
		offset int
		action string
	}{{0, "重命名"}, {10, "归档"}, {16, "删除"}} {
		x, y := cellOf(t, m, label)
		require.That(t, y == 0)
		for col := range ansi.StringWidth(label) {
			wantShape(t, m, x+col, y, pointerHand, "session actions")
		}
		wantShape(t, m, x+ansi.StringWidth(label), y, pointerText, "header gap")
		clickAt(t, m, x+tc.offset, y)
		mustContain(t, m, "重命名", "归档", "删除")
		require.That(t, len(m.top().options) == 3)
		x, y = cellFrom(t, m, tc.action, 1)
		clickAt(t, m, x, y)
		mustContain(t, m, tc.action+"会话")
		if tc.action == "删除" {
			expect(t, d, proto.MethodSessionsDeletePreview, nil)
		}
		press(t, m, key(tea.KeyEscape))
		require.That(t, m.top() == nil && m.cur == tb && tb.editor.Value() == "draft")
		noRequest(t, d)
	}
}

func TestMessageHeaderToggle(t *testing.T) {
	m, _, tb := wideLiveFixture(t)
	m.update(tea.WindowSizeMsg{Width: 300, Height: 36})
	tb.editor.SetValue("draft")
	rowsFit(t, m)
	l := m.lay
	row := rowsOf(m)[0]
	start, end := l.paneX+3, l.paneX+l.paneW
	header := ansi.Cut(row, start, end)
	require.That(t, strings.HasPrefix(header, "Title a") && strings.HasSuffix(header, "上下文   "), header)
	require.That(t, l.mainX > start && l.mainX+l.mainW < end && l.mainX+l.sessionActions.x == start)
	wantShape(t, m, start, 0, pointerHand, "session title")
	x, y := cellOf(t, m, "◫")
	divider := sideDivider(m)
	require.That(t, y == 0 && x == divider+2, x, divider)
	wantShape(t, m, x, y, pointerHand, "sidebar toggle")
	clickAt(t, m, x, y)
	rowsFit(t, m)
	require.That(t, m.lay.sideW == 0 && tb.editor.Value() == "draft")
	x, y = cellOf(t, m, "◫")
	clickAt(t, m, x, y)
	rowsFit(t, m)
	require.That(t, m.lay.sideW == l.sideW && m.lay.mainX == l.mainX && tb.editor.Value() == "draft")
}

func TestMessageHeaderStaysAboveScroll(t *testing.T) {
	m, tb := inspectorFixture(t, 80, 24, view.Item{ID: "a", Role: "assistant", Text: strings.Repeat("line\n\n", 50) + "last"})
	tb.follow = true
	for _, height := range []int{24, 23} {
		m.update(tea.WindowSizeMsg{Width: 80, Height: height})
		rows := rowsOf(m)
		require.That(t, strings.Contains(rows[0], "◫") && (strings.TrimSpace(rows[1]) == "") == (height == 24), rows[:3])
		before := tb.offset
		wheelAt(m, 10, 5, false)
		back := rowsOf(m)
		require.That(t, tb.offset < before && back[0] == rows[0] && !strings.Contains(strings.Join(back, "\n"), "last"), back)
		x, y := cellOf(t, m, "↓")
		clickAt(t, m, x, y)
		mustContain(t, m, "last")
	}
}
