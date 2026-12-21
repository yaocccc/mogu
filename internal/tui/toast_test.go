package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Dismiss the overlay before checking the content underneath it.
func dismissToast(t *testing.T, m *Model) {
	t.Helper()
	screen(m)
	g := m.lay.toast
	require.That(t, g.active, "expected a visible notification")
	clickAt(t, m, m.lay.mainX+g.x, g.y)
	require.That(t, m.toast.text == "", "notification did not dismiss")
}

func TestToastMessageCenter(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, _, _ := wideSideFixture(t, right)
		m.update(tea.WindowSizeMsg{Width: 301, Height: 30})
		m.opts.Theme.Text = "#abcdef"
		m.opts.Theme.Dim = "#112233"
		before := rowsOf(m)
		require.That(t, m.lay.sideW > 0 && m.lay.mainW < m.lay.paneW)
		x := m.lay.mainX + (m.lay.mainW-8)/2
		for _, level := range []string{levelInfo, levelWarning, levelError} {
			m.notify(level, "Ping")
			rows := strings.Split(m.View().Content, "\n")
			require.That(t, ansi.Strip(rows[0]) == before[0] && ansi.Strip(rows[1]) == before[1] && ansi.Strip(rows[5]) == before[5])
			for i, want := range []string{"╭──────╮", "│ Ping │", "╰──────╯"} {
				row := rows[2+i]
				require.That(t, ansi.Cut(ansi.Strip(row), x, x+8) == want, level, row)
				require.That(t, strings.Contains(row, "\x1b[38;2;17;34;51m"+ansi.Cut(want, 0, 1)), row)
				for col := range m.width {
					require.That(t, m.toastAt(col, 2+i) == (col >= x && col < x+8), col)
				}
			}
			const edge = "\x1b[38;2;17;34;51m│"
			_, rest, _ := strings.Cut(rows[3], edge)
			body, _, found := strings.Cut(rest, edge)
			require.That(t, found && ansi.Strip(body) == " Ping ", body)
			require.That(t, strings.Contains(body, "\x1b[38;2;171;205;239mPing"), body)
			require.That(t, !strings.Contains(body, "\x1b[48;"), "unexpected notification background", body)
			move(m, x, 2)
			require.That(t, m.toast.remaining > 0 && ansi.Strip(rows[2]) == rowsOf(m)[2], "border hover")
			clickAt(t, m, x+7, 4)
			mustNotContain(t, m, "Ping")
		}
	})
}

func TestToastWrap(t *testing.T) {
	m, _ := inspectorFixture(t, 90, 24, false)
	first := strings.Repeat("a", 67)
	second := strings.Repeat("界", 34)
	m.warn("\x1b[31m" + first + second + "\x1b[0m\n\nlast  ")
	rows := rowsOf(m)
	require.That(t, m.toast.text == first+second+"\n\nlast")
	require.That(t, m.lay.toast.w == 72 && m.lay.toast.h == 6)
	x := m.lay.mainX + (m.lay.mainW-72)/2
	for i, line := range []string{first, second, "", "last"} {
		require.That(t, ansi.Cut(rows[i+3], x, x+72) == "│ "+fit(line, 68)+" │", rows[i+3])
	}

	m.update(tea.WindowSizeMsg{Width: 9, Height: 10})
	m.notice("x")
	require.That(t, ansi.Cut(rowsOf(m)[2], 2, 7) == "│ x │" && m.lay.toast.w == 5)
	m.notice("\nx\n")
	require.That(t, ansi.Cut(rowsOf(m)[3], 2, 7) == "│ x │" && m.lay.toast.h == 5)
	m.notice("1234👩‍💻好")
	rows = rowsOf(m)
	require.That(t, rows[2] == "│ 1234 │ " && rows[3] == "│ 👩‍💻好 │ ", rows[2:4])
	for _, size := range []tea.WindowSizeMsg{{Width: 4, Height: 8}, {Width: 8, Height: 3}} {
		m.update(size)
		screen(m)
		require.That(t, !m.lay.toast.active)
	}
}

func TestToastSidebar(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, _, tb := wideSideFixture(t, right)
		m.update(tea.WindowSizeMsg{Width: 96, Height: 24})
		m.sideFocus = true
		m.notice(strings.Repeat("x", 70))
		screen(m)
		x := m.lay.mainX
		require.That(t, m.toastAt(x, 2) && m.toastAt(x+m.lay.mainW-1, 2))
		for col := range m.width {
			require.That(t, !m.inSide(col) || !m.toastAt(col, 2), col)
		}
		move(m, x, 2)
		require.That(t, m.toast.remaining > 0 && m.pointerShapeAt(x, 2) == pointerHand)
		clickAt(t, m, x, 2)
		require.That(t, m.toast.text == "" && m.cur == tb && m.sideFocus && m.picker == nil)

		m.update(tea.WindowSizeMsg{Width: 50, Height: 20})
		m.notice("Sidebar")
		require.That(t, strings.Contains(rowsOf(m)[2], "│ Sidebar │") && m.lay.fullSide)
		clickAt(t, m, 25, 1)
		require.That(t, m.toast.text == "" && m.sideFocus)
	})
}

func TestToastHoverLifetime(t *testing.T) {
	m, _ := inspectorFixture(t, 55, 24, false)
	hideAllDashboardWidgets(m)
	synctest.Test(t, func(t *testing.T) {
		m.notice("Pause")
		mustContain(t, m, "Pause")
		<-time.After(3 * time.Second)
		move(m, 27, 3)
		<-time.After(6 * time.Second)
		mustContain(t, m, "Pause")
		require.That(t, m.ensureTick() == nil, "hover alone kept the idle client ticking")
		move(m, 0, 2)
		require.That(t, m.toast.remaining == 0)
		ticking, _ := m.needsTick(time.Now())
		require.That(t, ticking, "no frame scheduled after leaving toast")
		<-time.After(2*time.Second - 1)
		mustContain(t, m, "Pause")
		<-time.After(1)
		move(m, 27, 3) // stale frame must not revive an expired toast
		mustNotContain(t, m, "Pause")

		m.notice("First")
		screen(m)
		move(m, 27, 3)
		require.That(t, m.toast.remaining == 5*time.Second)
		m.notice("Next")
		mustContain(t, m, "Next")
		require.That(t, m.toast.remaining == 0)
		<-time.After(5 * time.Second)
		mustNotContain(t, m, "Next")

		// Update schedules the next tick before View discovers the toast moved.
		m.notice("Resize")
		screen(m)
		move(m, 27, 3)
		require.That(t, m.toast.remaining == 5*time.Second)
		m.update(tea.WindowSizeMsg{Width: 40, Height: 24})
		check := m.ensureTick()
		require.That(t, check != nil, "missing tick for relayout")
		screen(m)
		require.That(t, m.toast.remaining == 0)
		_, next := m.Update(check())
		require.That(t, next != nil, "timer did not resume after relayout")
		<-time.After(5 * time.Second)
		mustNotContain(t, m, "Resize")

		m.fail("Error TTL")
		<-time.After(9*time.Second - 1)
		mustContain(t, m, "Error TTL")
		<-time.After(1)
		mustNotContain(t, m, "Error TTL")
		require.That(t, !m.lay.toast.active)
	})
}

func TestToastFullscreenInspector(t *testing.T) {
	m, _ := inspectorFixture(t, 55, 24, false, writeTool())
	clickInspectTarget(t, m, false)
	require.That(t, m.inspectorFullscreen())
	m.fail("Ping")
	require.That(t, ansi.Cut(rowsOf(m)[2], 23, 31) == "│ Ping │")
	m.openHelp()
	p := m.top()
	require.That(t, p != nil && ansi.Cut(rowsOf(m)[2], 23, 31) == "│ Ping │")
	move(m, 25, 1)
	require.That(t, m.toast.remaining > 0 && m.pointerShapeAt(25, 1) == pointerHand)
	_, copied := clipboard(t, pressAt(m, 25, 1))
	require.That(t, !copied && m.toast.text == "" && m.top() == p && m.inspectorFullscreen())
}

func TestToastOverSummary(t *testing.T) {
	m, d, tb := wideSideFixture(t, true)
	tb.editor.SetValue("draft")
	m.info.PluginWidgets = summaryWidgets()
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(tb.snapshot.Revision, "session notes"), nil))
	toggleSummary(t, m)
	m.update(tea.WindowSizeMsg{Width: 100, Height: 13})
	mustContain(t, m, "Notes", "session notes", "draft")
	before := m.View()
	g, editor := m.lay.summary, m.lay.editorTop
	require.That(t, g.active && before.Cursor != nil)
	m.warn(strings.Repeat("Update\n", 20))
	after := m.View()
	require.That(t, ansi.Cut(ansi.Strip(strings.Split(after.Content, "\n")[2]), 45, 55) == "│ Update │")
	require.That(t, m.lay.toast.h == m.height-1 && m.toastAt(50, m.height-1))
	require.That(t, m.lay.summary.h == g.h && m.lay.summary.y == g.y && m.lay.editorTop == editor)
	require.That(t, after.Cursor != nil && *before.Cursor == *after.Cursor && tb.editor.Value() == "draft")
	clickAt(t, m, 50, 1)
	mustContain(t, m, "session notes", "draft")
	mustNotContain(t, m, "Update")
}
