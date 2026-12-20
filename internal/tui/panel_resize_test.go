package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// rowsFit checks the frame without sending a window size (which would end
// a held gesture).
func rowsFit(t *testing.T, m *Model) {
	t.Helper()
	rows := rowsOf(m)
	require.Thatf(t, len(rows) == m.height, "%d rows, want %d", len(rows), m.height)
	for i, r := range rows {
		require.Thatf(t, ansi.StringWidth(r) == m.width, "row %d is %d wide, want %d: %q", i, ansi.StringWidth(r), m.width, r)
	}
}

// sideDivider is the sidebar's divider column on screen.
func sideDivider(m *Model) int {
	screen(m)
	if m.sideLeft() {
		return m.lay.sideW - 1
	}
	return m.sideX()
}

func TestSidebarDividerResizes(t *testing.T) { bothSides(t, testSidebarDivider) }

func testSidebarDivider(t *testing.T, right bool) {
	m, _, tb := wideSideFixture(t, right)
	typeText(t, m, "keep this draft")
	screen(m)
	require.Thatf(t, m.lay.sideW == 30 && m.lay.mainW == 90, "default split: side=%d main=%d", m.lay.sideW, m.lay.mainW)
	x := sideDivider(m)
	require.That(t, m.pointerShapeAt(x, 5) == pointerResize && m.pointerShapeAt(x, m.height-1) == pointerResize, "divider is not a resize target")
	// Wider by ten: the pointer moves into the main pane.
	to := render.Variant(right, x-10, x+10)
	require.That(t, pressAt(m, x, 5) == nil && m.resizing() && !m.sel.active(), "press on the divider did not start a resize")
	dragAt(m, to, 7)
	require.That(t, m.pointerShapeAt(to, 7) == pointerResize, "pointer lost its resize shape while dragging")
	require.That(t, !m.sel.active(), "dragging a divider selected text")
	cmd := releaseAt(m, to, 7)
	_, copied := clipboard(t, cmd)
	require.That(t, !copied && !m.resizing() && !m.sel.active(), "releasing the divider copied or kept the gesture")
	screen(m)
	require.Thatf(t, m.lay.sideW == 40 && m.lay.mainW == 80, "after drag: side=%d main=%d", m.lay.sideW, m.lay.mainW)
	require.Thatf(t, tb.editor.Value() == "keep this draft", "draft changed: %q", tb.editor.Value())
	checkGeometry(t, m, 120, 36)

	// The main pane keeps 40 columns; the sidebar at least 24.
	x = sideDivider(m)
	pressAt(m, x, 3)
	far := render.Variant(right, 0, m.width-1)
	dragAt(m, far, 3)
	releaseAt(m, far, 3)
	screen(m)
	require.Thatf(t, m.lay.mainW == minMain && m.lay.sideW == 80, "widest: side=%d main=%d", m.lay.sideW, m.lay.mainW)
	x = sideDivider(m)
	pressAt(m, x, 3)
	near := render.Variant(right, m.width-1, 0)
	dragAt(m, near, 3)
	releaseAt(m, near, 3)
	screen(m)
	require.Thatf(t, m.lay.sideW == minSidebar, "narrowest: side=%d", m.lay.sideW)
	checkGeometry(t, m, 120, 36)

	// A smaller terminal clamps the width without forgetting it.
	m.resize.sidebar = 70
	m.update(tea.WindowSizeMsg{Width: 100, Height: 30})
	screen(m)
	require.Thatf(t, m.lay.sideW == 60 && m.lay.mainW == 40, "clamped: side=%d main=%d", m.lay.sideW, m.lay.mainW)
	m.update(tea.WindowSizeMsg{Width: 160, Height: 40})
	screen(m)
	require.Thatf(t, m.lay.sideW == 70, "restored: side=%d", m.lay.sideW)
	checkGeometry(t, m, 160, 40)
}

func TestDividerGestureGuards(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	x := sideDivider(m)
	// Shift is the terminal's own selection.
	m.update(tea.MouseClickMsg{Button: tea.MouseLeft, Mod: tea.ModShift, X: x, Y: 4})
	require.That(t, !m.resizing(), "shift-press started a resize")
	releaseAt(m, x, 4)
	// A popup owns the mouse.
	m.push(m.confirm("", "title", "body", func(*Model) tea.Cmd { return nil }))
	screen(m)
	if _, ok := m.resizeEdge(x, 4); ok || m.pointerShapeAt(x, 4) == pointerResize {
		t.Fatal("divider is a target under a popup")
	}
	pressAt(m, x, 4)
	require.That(t, !m.resizing(), "press under a popup started a resize")
	m.modals = nil
	// Opening a new tab mid-gesture ends it; the width set so far stays.
	screen(m)
	pressAt(m, x, 4)
	dragAt(m, x+5, 4)
	m.update(key('n', tea.ModCtrl))
	require.That(t, !m.resizing(), "tab switch kept the gesture")
	screen(m)
	require.Thatf(t, m.lay.sideW == 35, "width after interrupted drag: %d", m.lay.sideW)
	// A motion without the button ends it too.
	x = sideDivider(m)
	pressAt(m, x, 4)
	m.update(tea.MouseMotionMsg{X: x + 3, Y: 4})
	require.Thatf(t, !m.resizing() && m.resize.sidebar == 35, "buttonless motion: resizing=%v width=%d", m.resizing(), m.resize.sidebar)
	// A window resize lets go.
	pressAt(m, x, 4)
	m.update(tea.WindowSizeMsg{Width: 130, Height: 36})
	require.That(t, !m.resizing(), "window resize kept the gesture")
	// The full-screen sidebar of a small terminal has no divider.
	m.update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.sideFocus = true
	screen(m)
	require.That(t, m.lay.fullSide, "expected the full-screen sidebar")
	for x := 0; x < m.width; x++ {
		if _, ok := m.resizeEdge(x, 3); ok {
			t.Fatalf("full-screen sidebar has a divider at %d", x)
		}
	}
}

func TestDetailDividerResizes(t *testing.T) { bothSides(t, testDetailDivider) }

func testDetailDivider(t *testing.T, right bool) {
	m, tb := inspectorFixture(t, 160, 40, right, writeTool())
	clickInspectTarget(t, m, false)
	screen(m)
	require.Thatf(t, m.inspectorOpen() && m.lay.detailW == 53 && m.lay.sideW == 30, "open: side=%d main=%d detail=%d", m.lay.sideW, m.lay.mainW, m.lay.detailW)
	x := m.lay.detailX
	require.That(t, m.pointerShapeAt(x, 10) == pointerResize, "details border is not a resize target")
	// The sidebar's divider stays a separate target.
	if detail, ok := m.resizeEdge(sideDivider(m), 10); !ok || detail {
		t.Fatal("sidebar divider lost with the details open")
	}
	docWidth := tb.docWidth
	pressAt(m, x, 10)
	require.That(t, m.resize.isDetail, "details border started a sidebar resize")
	dragAt(m, x-7, 12)
	screen(m)
	// While held, the transcript is not rebuilt; its rows are clipped.
	require.Thatf(t, tb.docWidth == docWidth && m.lay.detailW == 60, "while held: docWidth=%d (was %d) detail=%d", tb.docWidth, docWidth, m.lay.detailW)
	rowsFit(t, m)
	_, copied := clipboard(t, releaseAt(m, x-7, 12))
	require.That(t, !copied, "resize copied text")
	screen(m)
	require.Thatf(t, tb.docWidth == m.lay.mainW && m.lay.mainW == 70, "after release: docWidth=%d main=%d", tb.docWidth, m.lay.mainW)
	// At most down to a 40-column conversation, at least 20 columns.
	x = m.lay.detailX
	pressAt(m, x, 10)
	dragAt(m, 0, 10)
	releaseAt(m, 0, 10)
	screen(m)
	require.Thatf(t, m.lay.mainW == minMain && m.lay.detailW == 90, "widest details: main=%d detail=%d", m.lay.mainW, m.lay.detailW)
	x = m.lay.detailX
	pressAt(m, x, 10)
	dragAt(m, m.width-1, 10)
	releaseAt(m, m.width-1, 10)
	screen(m)
	require.Thatf(t, m.lay.detailW == minDetail, "narrowest details: %d", m.lay.detailW)
	checkGeometry(t, m, 160, 40)

	// Closing the details mid-gesture ends it; reopening keeps the width.
	x = m.lay.detailX
	pressAt(m, x, 10)
	press(t, m, key(tea.KeyEscape))
	require.That(t, !m.resizing(), "closing the details kept the gesture")
	clickInspectTarget(t, m, false)
	screen(m)
	require.Thatf(t, m.lay.detailW == minDetail, "reopened width %d", m.lay.detailW)

	// Full-screen details (below 60 columns) have no divider.
	m.update(tea.WindowSizeMsg{Width: 56, Height: 30})
	screen(m)
	require.That(t, m.inspectorFullscreen(), "expected full-screen details")
	for x := 0; x < m.width; x++ {
		if _, ok := m.resizeEdge(x, 5); ok {
			t.Fatalf("full-screen details have a divider at %d", x)
		}
	}
}

// Text in the details pane is still selected by dragging next to the border.
func TestDetailTextSelectionBesideTheDivider(t *testing.T) {
	m, _ := inspectorFixture(t, 160, 40, false, writeTool())
	clickInspectTarget(t, m, false)
	screen(m)
	left, width := m.inspectorContentBounds()
	pressAt(m, left, 1)
	require.That(t, !m.resizing() && m.sel.dragging, "press inside the details did not select")
	dragAt(m, left+width-1, 2)
	got, ok := clipboard(t, releaseAt(m, left+width-1, 2))
	require.Thatf(t, ok && got != "" && !strings.ContainsAny(got, "│┃"), "details copy %q", got)
	require.That(t, m.resize.detail == 0, "selection changed the width")
}

func TestTranscriptScrollbar(t *testing.T) {
	var long []string
	for i := range 80 {
		long = append(long, "row "+itoa(i))
	}
	m, tb := inspectorFixture(t, 120, 30, false, view.Item{ID: "a", Role: "assistant", Text: strings.Join(long, "\n\n")})
	tb.follow = true
	lastColumn := func() string {
		rows := rowsOf(m)
		col := m.lay.mainX + m.lay.mainW - 1
		var b strings.Builder
		for y := m.lay.bodyTop; y < m.lay.bodyTop+m.lay.bodyHeight; y++ {
			b.WriteString(ansi.Cut(rows[y], col, col+1))
		}
		return b.String()
	}
	// Following the end shows no bar.
	if col := lastColumn(); strings.ContainsAny(col, "│┃") {
		t.Fatalf("bar without a scroll: %q", col)
	}
	wheelAt(m, m.lay.mainX+10, 5, false)
	bar := lastColumn()
	require.Thatf(t, !tb.follow && strings.Contains(bar, "┃") && strings.Count(bar, "┃")+strings.Count(bar, "│") == m.lay.bodyHeight, "bar after a wheel: %q", bar)
	start, size := transcriptThumb(tb.doc.LineCount(), m.lay.bodyHeight, tb.offset)
	want := strings.Repeat("│", start) + strings.Repeat("┃", size) + strings.Repeat("│", m.lay.bodyHeight-start-size)
	require.Thatf(t, bar == want, "thumb %q, want %q", bar, want)
	if ok, _ := m.needsTick(time.Now()); !ok {
		t.Fatal("no frame scheduled to hide the bar")
	}
	// A copy never includes it.
	x, y := cellOf(t, m, "row "+itoa(tb.offset/2+1))
	pressAt(m, x, y)
	dragAt(m, m.lay.mainX+m.lay.mainW-1, y+2)
	got, ok := clipboard(t, releaseAt(m, m.lay.mainX+m.lay.mainW-1, y+2))
	require.Thatf(t, ok && !strings.ContainsAny(got, "│┃"), "copy with the bar: %q", got)
	// Dismiss the copy notification: its right border shares the track's column and glyph.
	x, y = cellOf(t, m, m.tr("Copied", "已复制"))
	clickAt(t, m, x, y)
	require.That(t, lastColumn() == bar, "dismissing the notification changed the scrollbar")
	// It hides after a short while.
	tb.scrollbarUntil = time.Now().Add(-1)
	require.That(t, !strings.ContainsAny(lastColumn(), "│┃"), "bar did not hide")
	// Paging shows it again.
	press(t, m, key(tea.KeyPgUp))
	require.That(t, tb.scrollbarVisible(time.Now()) && strings.Contains(lastColumn(), "┃"), "keys did not show the bar")
	// A short conversation never shows it.
	short, sb := inspectorFixture(t, 120, 30, false, view.Item{ID: "a", Role: "assistant", Text: "short"})
	wheelAt(short, short.lay.mainX+10, 3, false)
	require.That(t, sb.scrollbarVisible(time.Now()), "wheel did not note the scroll")
	for _, r := range rowsOf(short)[:short.lay.bodyHeight] {
		require.That(t, !strings.ContainsAny(r, "┃"), "bar on a conversation that fits")
	}
}

func TestTranscriptThumb(t *testing.T) {
	for _, c := range []struct{ total, height, offset, start, size int }{
		{10, 10, 0, 0, 0},
		{5, 10, 0, 0, 0},
		{100, 10, 0, 0, 1},
		{100, 10, 90, 9, 1},
		{100, 10, 200, 9, 1},
		{20, 10, 5, 2, 5},
		{20, 10, 10, 5, 5},
	} {
		if start, size := transcriptThumb(c.total, c.height, c.offset); start != c.start || size != c.size {
			t.Fatalf("%+v: start=%d size=%d", c, start, size)
		}
	}
}
