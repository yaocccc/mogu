package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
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
		width                   int
		path, detail, fullTitle bool
	}{
		{80, true, true, true},
		{51, false, true, true},
		{44, false, false, true},
		{30, false, false, false},
	} {
		m.update(tea.WindowSizeMsg{Width: tc.width, Height: 24})
		rowsFit(t, m)
		rows := rowsOf(m)
		header := rows[0]
		require.That(t, strings.HasPrefix(strings.TrimSpace(header), "◫") && strings.Contains(header, "项目") && strings.Contains(header, " 10.2%") && strings.HasSuffix(strings.TrimSpace(header), " main"), header)
		require.That(t, strings.Contains(header, "/p") == tc.path && strings.Contains(header, "101.7K/1M") == tc.detail && strings.Contains(header, title) == tc.fullTitle, header)
		require.That(t, strings.TrimSpace(rows[1]) == "" && strings.TrimSpace(rows[2]) != "", rows[:3])
		if tc.path {
			require.That(t, strings.Contains(header, title+" /p ›"), header)
		}
		x, y := cellOf(t, m, "›")
		require.That(t, y == 0, header)
		wantShape(t, m, x, y, pointerHand, "session actions")
		if tc.detail {
			x, y := cellOf(t, m, "101.7K")
			wantShape(t, m, x, y, pointerHand, "context counts")
		}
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

func TestMessageHeaderActions(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, d, tb := wideSideFixture(t, right)
		tb.editor.SetValue("draft")
		const label = "Title a /project ›"
		for _, tc := range []struct {
			offset int
			action string
		}{{0, "重命名"}, {7, "关闭"}, {10, "归档"}, {17, "删除"}} {
			x, y := cellOf(t, m, label)
			require.That(t, y == 0)
			for col := range ansi.StringWidth(label) {
				wantShape(t, m, x+col, y, pointerHand, "session actions")
			}
			wantShape(t, m, x+ansi.StringWidth(label), y, pointerText, "header gap")
			clickAt(t, m, x+tc.offset, y)
			mustContain(t, m, "重命名", "关闭", "归档", "删除")
			x, y = cellFrom(t, m, tc.action, 1)
			clickAt(t, m, x, y)
			mustContain(t, m, tc.action+"会话")
			press(t, m, key(tea.KeyEscape))
			require.That(t, m.top() == nil && m.cur == tb && tb.editor.Value() == "draft")
			noRequest(t, d)
		}
	})
}

func TestMessageHeaderToggle(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, _, tb := wideSideFixture(t, right)
		m.update(tea.WindowSizeMsg{Width: 300, Height: 36})
		tb.editor.SetValue("draft")
		rowsFit(t, m)
		l := m.lay
		row := rowsOf(m)[0]
		column := ansi.Cut(row, l.mainX, l.mainX+l.mainW)
		require.That(t, strings.HasPrefix(column, "Title a") && strings.HasSuffix(column, "上下文"), column)
		x, y := cellOf(t, m, "◫")
		divider := sideDivider(m)
		require.That(t, y == 0 && x >= divider-2 && x <= divider+2, x, divider)
		wantShape(t, m, x, y, pointerHand, "sidebar toggle")
		clickAt(t, m, x, y)
		rowsFit(t, m)
		require.That(t, m.lay.sideW == 0 && tb.editor.Value() == "draft")
		x, y = cellOf(t, m, "◫")
		clickAt(t, m, x, y)
		rowsFit(t, m)
		require.That(t, m.lay.sideW == l.sideW && m.lay.mainX == l.mainX && tb.editor.Value() == "draft")
	})
}

func TestMessageHeaderStaysAboveScroll(t *testing.T) {
	m, tb := inspectorFixture(t, 80, 24, false, view.Item{ID: "a", Role: "assistant", Text: strings.Repeat("line\n\n", 50) + "last"})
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
