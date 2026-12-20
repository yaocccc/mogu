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

func TestToastPaneEdge(t *testing.T) {
	bothSides(t, func(t *testing.T, right bool) {
		m, _, _ := wideSideFixture(t, right)
		m.update(tea.WindowSizeMsg{Width: 300, Height: 30})
		header := rowsOf(m)[0]
		end := m.lay.paneX + m.lay.paneW
		require.That(t, m.lay.sideW > 0 && end-8 > m.lay.mainX+m.lay.mainW)
		th := m.opts.Theme
		for _, level := range []string{levelInfo, levelWarning, levelError} {
			m.notify(level, "Ping")
			rows := strings.Split(m.View().Content, "\n")
			require.That(t, ansi.Strip(rows[0]) == header)
			for i, want := range []string{"╭──────╮", "│ Ping │", "╰──────╯"} {
				got := ansi.Cut(ansi.Strip(rows[1+i]), end-8, end)
				require.Thatf(t, got == want, "%s row %d: got %q, want %q", level, 1+i, got, want)
			}
			edge := paint("│", th.Dim)
			require.That(t, strings.Contains(rows[1], paint("╭──────╮", th.Dim)) &&
				strings.Contains(rows[2], edge+" "+paint("Ping", th.Text)+" "+edge), level)
			clickAt(t, m, end-1, 2)
			mustNotContain(t, m, "Ping")
		}
	})
}

func TestToastHoverCopy(t *testing.T) {
	m, _ := inspectorFixture(t, 8, 14, false)
	m.notice("x")
	before := rowsOf(m)
	move(m, 7, 3) // bottom corner, even at the minimum pane width
	rows := rowsOf(m)
	require.That(t, strings.HasSuffix(rows[1], "╭copy╮") && rows[2] == before[2] && rows[3] == before[3], rows[1:4])
	got, ok := clipboard(t, pressAt(m, 3, 1))
	require.That(t, ok && got == "x" && rowsOf(m)[2] == before[2], got)
	clickAt(t, m, 7, 1)
	require.That(t, !strings.Contains(rowsOf(m)[1], "copy"))

	m.update(tea.WindowSizeMsg{Width: 20, Height: 12})
	want := "a long line that wraps\nsecond\nthird\nlast"
	m.warn("\x1b[31m" + want + "\x1b[0m  ")
	mustNotContain(t, m, "last")
	move(m, 14, 2)
	require.That(t, strings.HasSuffix(rowsOf(m)[1], " copy ╮"))
	got, ok = clipboard(t, pressAt(m, 17, 1))
	require.That(t, ok && got == want, got)
	mustContain(t, m, "a long line", "copy")
}

func TestToastHoverLifetime(t *testing.T) {
	m, _ := inspectorFixture(t, 55, 24, false)
	hideAllDashboardWidgets(m)
	synctest.Test(t, func(t *testing.T) {
		m.notice("Pause")
		mustContain(t, m, "Pause")
		<-time.After(3 * time.Second)
		move(m, 54, 2)
		<-time.After(6 * time.Second)
		mustContain(t, m, "Pause", "copy")
		require.That(t, m.ensureTick() == nil, "hover alone kept the idle client ticking")
		move(m, 0, 2)
		mustNotContain(t, m, "copy")
		ticking, _ := m.needsTick(time.Now())
		require.That(t, ticking, "no frame scheduled after leaving toast")
		<-time.After(2*time.Second - 1)
		mustContain(t, m, "Pause")
		<-time.After(1)
		move(m, 54, 2) // stale frame must not revive an expired toast
		mustNotContain(t, m, "Pause", "copy")

		m.notice("First")
		screen(m)
		move(m, 53, 1)
		mustContain(t, m, "copy")
		m.notice("Next")
		mustContain(t, m, "Next")
		mustNotContain(t, m, "copy")
		<-time.After(5 * time.Second)
		mustNotContain(t, m, "Next")

		// Update schedules the next tick before View discovers the toast moved.
		m.notice("Resize")
		screen(m)
		move(m, 54, 1)
		mustContain(t, m, "copy")
		m.update(tea.WindowSizeMsg{Width: 40, Height: 24})
		check := m.ensureTick()
		require.That(t, check != nil, "missing tick for relayout")
		mustNotContain(t, m, "copy")
		_, next := m.Update(check())
		require.That(t, next != nil, "timer did not resume after relayout")
		<-time.After(5 * time.Second)
		mustNotContain(t, m, "Resize")
	})
}

func TestToastFullscreenInspector(t *testing.T) {
	m, _ := inspectorFixture(t, 55, 24, false, writeTool())
	clickInspectTarget(t, m, false)
	require.That(t, m.inspectorFullscreen())
	m.opts.Theme.Dim = ""
	m.fail("Ping")
	rows := strings.Split(m.View().Content, "\n")
	require.That(t, strings.Contains(rows[0], paint("╭──────╮", m.opts.Theme.Muted)))
	require.That(t, ansi.Cut(ansi.Strip(rows[1]), 46, 54) == "│ Ping │")
	move(m, 53, 1)
	require.That(t, ansi.Cut(rowsOf(m)[0], 46, 54) == "╭ copy ╮")
	move(m, 49, 0)
	require.That(t, m.pointerShapeAt(49, 0) == pointerHand)
	got, ok := clipboard(t, pressAt(m, 49, 0))
	require.That(t, ok && got == "Ping" && m.inspectorFullscreen(), got)
	m.openHelp()
	mustNotContain(t, m, "Ping")
	m.modals = nil
	mustContain(t, m, "Ping")
	mustNotContain(t, m, "copy")
	clickAt(t, m, 50, 1)
	mustNotContain(t, m, "Ping")
}

func TestToastBelowSummary(t *testing.T) {
	m, d, tb := wideSideFixture(t, true)
	tb.editor.SetValue("draft")
	m.info.PluginWidgets = summaryWidgets()
	d.on(proto.MethodSessionSummary, fixedReply(summaryResult(tb.snapshot.Revision, "session notes"), nil))
	toggleSummary(t, m)
	mustContain(t, m, "session notes")
	m.warn(strings.Repeat("Update\n", 40))

	// Five rows cannot hold both frames; six can show one line of each.
	m.update(tea.WindowSizeMsg{Width: 100, Height: 12})
	mustContain(t, m, "Notes", "session notes", "draft")
	mustNotContain(t, m, "Update")
	m.update(tea.WindowSizeMsg{Width: 100, Height: 13})
	rows := rowsOf(m)
	require.That(t, strings.Contains(rows[2], "Notes") && strings.Contains(rows[5], "Update…"), rows[1:7])
	mustContain(t, m, "draft")

	// The five-row summary ends on row 5; the status and editor start at 24.
	m.update(tea.WindowSizeMsg{Width: 300, Height: 30})
	rows = rowsOf(m)
	end := m.lay.paneX + m.lay.paneW
	require.That(t, strings.Contains(rows[4], "session notes") && ansi.Cut(rows[5], end-1, end) == "╯")
	require.That(t, ansi.Cut(rows[6], end-1, end) == "╮" && ansi.Cut(rows[7], end-11, end) == "│ Update  │")
	require.That(t, ansi.Cut(rows[22], end-11, end) == "│ Update… │" && ansi.Cut(rows[23], end-1, end) == "╯")
	move(m, end-1, 23)
	require.That(t, ansi.Cut(rowsOf(m)[6], end-7, end) == " copy ╮")
	got, ok := clipboard(t, pressAt(m, end-4, 6))
	require.That(t, ok && got == strings.TrimSpace(strings.Repeat("Update\n", 40)), got)
	clickAt(t, m, end-1, 7)
	mustNotContain(t, m, "Update")
}
