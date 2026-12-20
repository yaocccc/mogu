package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// Tool inspector tests, after pi-goui internal/core/ui/tool_inspector_test.go.

func writeTool() view.Item {
	var source []string
	for i := 1; i <= 35; i++ {
		source = append(source, fmt.Sprintf("line-%02d %s END-%02d", i, strings.Repeat("long", 8), i))
	}
	args := raw(map[string]string{"path": "/tmp/inspect.go", "content": strings.Join(source, "\n")})
	return view.Item{ID: "write-1", Role: "tool", ToolName: "write", Arguments: args, HasResult: true, Text: "Wrote file"}
}

func childTool() view.Item {
	row := func(index int, title, summary string) view.DisplayRow {
		return view.DisplayRow{Spans: []view.PluginSpan{{Text: title}}, Key: itoa(index), Action: &view.DisplayAction{ID: "target-" + itoa(index), Label: summary}}
	}
	return view.Item{ID: "w", Role: "tool", ToolName: "review", HasResult: true, Text: "{}", Display: &view.ToolDisplay{
		Plugin: "example", Title: []view.PluginSpan{{Text: "Review"}}, Expanded: true,
		Blocks: []view.DisplayBlock{{Kind: "list", Rows: []view.DisplayRow{row(0, "Port cards", "Cards ported"), row(1, "Check widths", "Widths fine")}}},
	}}
}

// inspectorFixture shows items expanded in the focused tab at w×h.
func inspectorFixture(t *testing.T, w, h int, right bool, items ...view.Item) (*Model, *tab) {
	t.Helper()
	m, _ := modelFixture(t)
	m.opts.SidebarRight = right
	m.update(tea.WindowSizeMsg{Width: w, Height: h})
	tb := m.cur
	tb.snapshot.Items = items
	tb.ready, tb.expanded, tb.follow, tb.offset, tb.dirty = true, true, false, 0, true
	screen(m)
	return m, tb
}

// inspectTarget finds the first revealed button and its block.
func inspectTarget(t *testing.T, m *Model, task bool) hitRect {
	t.Helper()
	screen(m)
	for y := 0; y < m.height; y++ {
		for x := 0; x < m.width; x++ {
			if b, rect, ok := m.toolInspectBlock(x, y); ok && (b.InspectorTask != "") == task {
				return rect
			}
		}
	}
	t.Fatalf("no inspector button in\n%s", screen(m))
	return hitRect{}
}

// clickInspectTarget hovers and clicks the first revealed button of the kind.
func clickInspectTarget(t *testing.T, m *Model, task bool) {
	t.Helper()
	rect := inspectTarget(t, m, task)
	move(m, rect.x, rect.y)
	clickCell(m, rect.x, rect.y)
}

func hasInspectTarget(m *Model) bool {
	screen(m)
	for y := 0; y < m.height; y++ {
		for x := 0; x < m.width; x++ {
			if _, _, ok := m.toolInspectBlock(x, y); ok {
				return true
			}
		}
	}
	return false
}

func move(m *Model, x, y int) { m.update(tea.MouseMotionMsg{X: x, Y: y}) }
func clickCell(m *Model, x, y int) {
	m.update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: y})
	m.update(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: x, Y: y})
}
func wheelAt(m *Model, x, y int, down bool) {
	m.update(tea.MouseWheelMsg{Button: render.Variant(down, tea.MouseWheelDown, tea.MouseWheelUp), X: x, Y: y})
}

func rowsOf(m *Model) []string { return strings.Split(screen(m), "\n") }

func TestToolInspectorHoverOpenScrollClose(t *testing.T) { bothSides(t, testToolInspector) }

func testToolInspector(t *testing.T, right bool) {
	m, tb := inspectorFixture(t, 160, 40, right, writeTool())
	rect := inspectTarget(t, m, false)
	require.That(t, !strings.Contains(screen(m), m.toolInspectButton()), "button without hover")
	before := rowsOf(m)
	move(m, rect.x, rect.y)
	rows := rowsOf(m)
	got := ansi.Cut(rows[rect.y], rect.x, rect.x+rect.w)
	require.Thatf(t, got == m.toolInspectButton(), "button geometry: %q in %q", got, rows[rect.y])
	require.That(t, rows[rect.y-1] == before[rect.y-1], "hover changed the card's top border")
	require.That(t, m.pointerShapeAt(rect.x, rect.y) == pointerHand, "button is not a pointer target")
	// Two cells before the label still reveal it; two rows away does not.
	move(m, rect.x-2, rect.y+1)
	require.That(t, strings.Contains(screen(m), m.toolInspectButton()), "not revealed next to the button")
	move(m, rect.x, rect.y+2)
	require.That(t, !strings.Contains(screen(m), m.toolInspectButton()), "revealed two rows away")
	move(m, 0, 0)
	require.That(t, rowsOf(m)[rect.y] == before[rect.y], "row not restored after hover")

	// The padded label is clickable; the card does not fold.
	move(m, rect.x, rect.y)
	clickCell(m, rect.x+rect.w-1, rect.y)
	require.Thatf(t, m.inspectorOpen() && tb.expanded && len(tb.folds) == 0, "click did not open the inspector (folds %v)", tb.folds)
	rows = rowsOf(m)
	require.Thatf(t, m.lay.sideW == 30 && m.lay.detailW == 53 && m.lay.mainW == 77, "panes side=%d main=%d detail=%d", m.lay.sideW, m.lay.mainW, m.lay.detailW)
	wantX := 30 + 77
	if right {
		wantX = 77
	}
	require.That(t, m.lay.detailX == wantX, "misplaced detail pane")
	for _, row := range rows {
		pane := ansi.Cut(row, wantX, wantX+53)
		require.Thatf(t, strings.HasPrefix(pane, "│ ") && strings.HasSuffix(pane, " "), "expected a single divider beside the details: %q", pane)
	}
	title := ansi.Cut(rows[0], wantX, wantX+53)
	require.Thatf(t, strings.Contains(title, "write /tmp/inspect.go") && strings.Contains(title, m.inspectorCloseButton()), "title row %q", title)
	require.Thatf(t, strings.Contains(ansi.Cut(rows[39], wantX, wantX+53), "1–38 / ") && strings.Contains(rows[39], "· 滚轮 · esc"), "status row %q", rows[39])
	require.That(t, strings.Contains(screen(m), "line-01 long"), "details lack the file content")

	// The wheel scrolls three rows and stops at the end.
	n := inspectorRowCount(m.inspector.rows)
	wheelAt(m, wantX+5, 10, true)
	require.Thatf(t, m.inspector.offset == 3, "offset %d after one wheel step", m.inspector.offset)
	for range n {
		wheelAt(m, wantX+5, 10, true)
	}
	bottom := n - m.inspectorBodyHeight()
	require.Thatf(t, m.inspector.offset == bottom, "offset %d, bottom %d", m.inspector.offset, bottom)
	wheelAt(m, wantX+5, 10, false)
	require.That(t, m.inspector.offset == n-m.inspectorBodyHeight()-3, "wheel up")
	require.That(t, strings.Contains(screen(m), fmt.Sprintf("/ %d · 滚轮 · esc", n)), "status lacks the row count")

	// The close button is a pointer target and closes the pane.
	closeRect, ok := m.inspectorCloseRect()
	require.That(t, ok && m.pointerShapeAt(closeRect.x, closeRect.y) == pointerHand && m.pointerShapeAt(closeRect.x, closeRect.y+3) == pointerText, "close button pointer")
	clickCell(m, closeRect.x+1, closeRect.y)
	require.That(t, !m.inspectorOpen() && m.inspector.itemID == "", "close button did not close")
	screen(m)
	require.Thatf(t, m.lay.detailW == 0 && m.lay.paneW == 130 && m.lay.mainW == mainColumnWidth(130), "main pane not restored: %d %d", m.lay.paneW, m.lay.mainW)

	// Esc closes too and does not reach the editor or the run.
	clickInspectTarget(t, m, false)
	require.That(t, m.inspectorOpen(), "reopen")
	m.update(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.That(t, !m.inspectorOpen(), "Esc did not close")
}

// Below 144 columns the open inspector hides the sidebar; below 96 there is
// none anyway: 80×24 splits 54 + 26.
func TestToolInspectorSplitSizes(t *testing.T) {
	for _, c := range []struct{ w, h, side, main, detail int }{{120, 36, 0, 80, 40}, {80, 24, 0, 54, 26}, {144, 40, 30, 66, 48}} {
		m, _ := inspectorFixture(t, c.w, c.h, false, writeTool())
		clickInspectTarget(t, m, false)
		screen(m)
		require.Thatf(t, m.inspectorOpen() && m.lay.sideW == c.side && m.lay.mainW == c.main && m.lay.detailW == c.detail, "%dx%d: side=%d main=%d detail=%d", c.w, c.h, m.lay.sideW, m.lay.mainW, m.lay.detailW)
		checkGeometry(t, m, c.w, c.h)
		require.Thatf(t, !strings.Contains(screen(m), m.toolInspectButton()), "%dx%d: button left behind under the pointer", c.w, c.h)
	}
}

// Below 60 columns the details replace the main pane and own the keys.
func TestToolInspectorFullscreen(t *testing.T) {
	m, tb := inspectorFixture(t, 50, 24, false, writeTool())
	clickInspectTarget(t, m, false)
	require.That(t, m.inspectorFullscreen(), "not full screen")
	rows := rowsOf(m)
	if len(rows) != 24 || !strings.HasPrefix(rows[0], " write /tmp/inspect.go") || !strings.Contains(rows[23], "· 滚轮 · esc") {
		t.Fatalf("full-screen frame:\n%s", strings.Join(rows, "\n"))
	}
	require.That(t, !strings.Contains(screen(m), "发送") && m.View().Cursor == nil, "editor still visible")
	require.That(t, !hasInspectTarget(m), "button behind the full-screen pane")
	press(t, m, key('x'), key(tea.KeyEnter))
	if tb.editor.Value() != "" {
		t.Fatalf("typing reached the hidden editor: %q", tb.editor.Value())
	}
	wheelAt(m, 10, 10, true)
	require.That(t, m.inspector.offset == 3, "full-screen wheel")
	// A click anywhere but the close button stays in the pane.
	clickCell(m, 10, 22)
	require.That(t, m.inspectorOpen(), "click closed the pane")
	press(t, m, key(tea.KeyEscape))
	require.That(t, !m.inspectorOpen() && strings.Contains(screen(m), "发送"), "Esc did not restore the conversation")
}

// Built-in tools open their full output in the details pane.
func TestToolInspectorShowsFullBuiltInOutput(t *testing.T) {
	var out []string
	for i := 1; i <= 30; i++ {
		out = append(out, fmt.Sprintf("BIG_LINE_%d", i))
	}
	bash := view.Item{ID: "bash-1", Role: "tool", ToolName: "bash", Arguments: raw(map[string]string{"command": "seq 30"}), HasResult: true, Text: strings.Join(out, "\n")}
	m, tb := inspectorFixture(t, 120, 36, false, bash)
	tb.dirty = true
	clickInspectTarget(t, m, false)
	require.That(t, m.inspectorOpen(), "not open")
	require.That(t, strings.Contains(screen(m), "BIG_LINE_1"), "details lack the output")
	for range 5 {
		wheelAt(m, m.lay.detailX+3, 10, true)
	}
	// The transcript card stops at line 8; the details show every line.
	if s := screen(m); !strings.Contains(s, "BIG_LINE_30") || !strings.Contains(s, "/ 34 · 滚轮 · esc") {
		t.Fatalf("details lack the last line:\n%s", s)
	}
}

// No button on folded cards, under a popup or toast, or on short screens.
func TestToolInspectorButtonHidden(t *testing.T) {
	m, tb := inspectorFixture(t, 72, 36, true, writeTool())
	rect := inspectTarget(t, m, false)

	tb.expanded = false
	tb.dirty = true
	require.That(t, !hasInspectTarget(m), "button on a folded card")
	tb.expanded, tb.dirty = true, true
	inspectTarget(t, m, false)

	m.notice(strings.Repeat("x", 68*rect.y))
	screen(m)
	g := m.lay.toast
	require.That(t, m.toastAt(rect.x, rect.y), "toast missed the button")
	for y := g.y; y < g.y+g.h; y++ {
		for x := g.x; x < g.x+g.w; x++ {
			_, _, ok := m.toolInspectBlock(m.lay.mainX+x, y)
			require.That(t, !(ok), "button under the toast")
		}
	}
	clickCell(m, rect.x, rect.y)
	require.That(t, !m.inspectorOpen() && m.toast.text == "", "toast click reached inspector")

	m.openHelp()
	require.That(t, !hasInspectTarget(m), "button under a popup")
	m.modals = nil

	m.update(tea.WindowSizeMsg{Width: 72, Height: 7})
	require.That(t, !hasInspectTarget(m), "button on a short screen")
	m.update(tea.WindowSizeMsg{Width: 72, Height: 36})
	move(m, rect.x, rect.y)
	require.That(t, strings.Contains(screen(m), m.toolInspectButton()), "button gone after restoring")
}

// The parent keeps its own inspector button alongside declared child rows.
func TestToolInspectorDisplayChild(t *testing.T) {
	m, d, tb, _ := childSession(t, 160, 40)
	s := screen(m)
	require.Thatf(t, strings.Contains(s, "Port cards") && strings.Contains(s, "Check widths"), "child card not rendered by the tool views:\n%s", s)
	inspectTarget(t, m, false)
	rect := inspectTarget(t, m, true)
	move(m, rect.x, rect.y)
	require.That(t, strings.Contains(screen(m), m.toolInspectButton()), "task button not drawn")
	clickDrain(t, m, rect.x, rect.y)
	onlyToolView(t, d, tb, "w", "target-0")
	require.Thatf(t, m.inspectorOpen() && m.inspector.itemID == "w" && m.inspector.task != "", "task not inspected: %+v", m.inspector)
	s = screen(m)
	require.Thatf(t, strings.Contains(s, "Cards ported") && strings.Contains(s, "Port cards"), "task summary:\n%s", s)
	// The task vanishes with a reloaded batch: the pane closes.
	tb.snapshot.Items = []view.Item{writeTool()}
	tb.dirty = true
	m.update(tea.MouseMotionMsg{X: 0, Y: 0})
	require.That(t, m.inspector.itemID == "", "inspector kept after its item disappeared")
}

// The inspector belongs to its tab: switching closes it for good.
func TestToolInspectorClosesOnTabSwitch(t *testing.T) {
	m, d := modelFixture(t)
	m.update(tea.WindowSizeMsg{Width: 160, Height: 40})
	a := focusLive(t, m, d, "a")
	a.snapshot.Items = []view.Item{writeTool()}
	a.expanded, a.follow, a.offset, a.dirty = true, false, 0, true
	clickInspectTarget(t, m, false)
	require.That(t, m.inspectorOpen(), "not open")
	focusLive(t, m, d, "b")
	require.That(t, m.inspector.itemID == "", "inspector kept on another tab")
	drain(t, m, focusTab(m, "a"))
	require.That(t, !m.inspectorOpen(), "inspector came back with its tab")
}
