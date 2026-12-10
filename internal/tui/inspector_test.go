package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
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

func workerTool() view.Item {
	return view.Item{ID: "w", Role: "tool", ToolName: "worker", HasResult: true, Text: "{}",
		Details: json.RawMessage(`{"kind":"worker-ui","batchId":"batch-demo","total":2,"completed":2,"tasks":[` +
			`{"index":0,"mode":"implement","title":"Port cards","objective":"Port the worker cards","status":"completed","requestedPreset":"normal","usage":{"input":10,"lastInput":1200,"output":300,"turns":2},"result":{"status":"completed","summary":["Cards ported"]}},` +
			`{"index":1,"mode":"test","title":"Check widths","objective":"Verify widths","status":"completed","usage":{"input":5,"output":20,"turns":1},"result":{"status":"completed","summary":["Widths fine"]}}]}`)}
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
	b := tea.MouseWheelUp
	if down {
		b = tea.MouseWheelDown
	}
	m.update(tea.MouseWheelMsg{Button: b, X: x, Y: y})
}

func rowsOf(m *Model) []string { return strings.Split(screen(m), "\n") }

func TestToolInspectorHoverOpenScrollClose(t *testing.T) { bothSides(t, testToolInspector) }

func testToolInspector(t *testing.T, right bool) {
	m, tb := inspectorFixture(t, 160, 40, right, writeTool())
	rect := inspectTarget(t, m, false)
	if strings.Contains(screen(m), m.toolInspectButton()) {
		t.Fatal("button without hover")
	}
	before := rowsOf(m)
	move(m, rect.x, rect.y)
	rows := rowsOf(m)
	if got := ansi.Cut(rows[rect.y], rect.x, rect.x+rect.w); got != m.toolInspectButton() {
		t.Fatalf("button geometry: %q in %q", got, rows[rect.y])
	}
	if rows[rect.y-1] != before[rect.y-1] {
		t.Fatal("hover changed the card's top border")
	}
	if m.pointerShapeAt(rect.x, rect.y) != pointerHand {
		t.Fatal("button is not a pointer target")
	}
	// Two cells before the label still reveal it; two rows away does not.
	move(m, rect.x-2, rect.y+1)
	if !strings.Contains(screen(m), m.toolInspectButton()) {
		t.Fatal("not revealed next to the button")
	}
	move(m, rect.x, rect.y+2)
	if strings.Contains(screen(m), m.toolInspectButton()) {
		t.Fatal("revealed two rows away")
	}
	move(m, 0, 0)
	if rowsOf(m)[rect.y] != before[rect.y] {
		t.Fatal("row not restored after hover")
	}

	// The padded label is clickable; the card does not fold.
	move(m, rect.x, rect.y)
	clickCell(m, rect.x+rect.w-1, rect.y)
	if !m.inspectorOpen() || !tb.expanded || len(tb.folds) != 0 {
		t.Fatalf("click did not open the inspector (folds %v)", tb.folds)
	}
	rows = rowsOf(m)
	if m.lay.sideW != 30 || m.lay.detailW != 53 || m.lay.mainW != 77 {
		t.Fatalf("panes side=%d main=%d detail=%d", m.lay.sideW, m.lay.mainW, m.lay.detailW)
	}
	wantX := 30 + 77
	if right {
		wantX = 77
	}
	if m.lay.detailX != wantX || ansi.Cut(rows[0], wantX, wantX+1) != "┌" || ansi.Cut(rows[0], wantX+52, wantX+53) != "┐" {
		t.Fatalf("detail pane at %d: %q", m.lay.detailX, rows[0])
	}
	title := ansi.Cut(rows[1], wantX, wantX+53)
	if !strings.Contains(title, "write /tmp/inspect.go") || !strings.Contains(title, m.inspectorCloseButton()) {
		t.Fatalf("title row %q", title)
	}
	if !strings.Contains(ansi.Cut(rows[38], wantX, wantX+53), "1–36 / ") || !strings.Contains(rows[38], "· 滚轮 · Esc") {
		t.Fatalf("status row %q", rows[38])
	}
	if !strings.Contains(screen(m), "line-01 long") {
		t.Fatal("details lack the file content")
	}

	// The wheel scrolls three rows and stops at the end.
	n := inspectorRowCount(m.inspector.rows)
	wheelAt(m, wantX+5, 10, true)
	if m.inspector.offset != 3 {
		t.Fatalf("offset %d after one wheel step", m.inspector.offset)
	}
	for range n {
		wheelAt(m, wantX+5, 10, true)
	}
	if bottom := n - m.inspectorBodyHeight(); m.inspector.offset != bottom {
		t.Fatalf("offset %d, bottom %d", m.inspector.offset, bottom)
	}
	wheelAt(m, wantX+5, 10, false)
	if m.inspector.offset != n-m.inspectorBodyHeight()-3 {
		t.Fatal("wheel up")
	}
	if !strings.Contains(screen(m), fmt.Sprintf("/ %d · 滚轮 · Esc", n)) {
		t.Fatal("status lacks the row count")
	}

	// The close button is a pointer target and closes the pane.
	closeRect, ok := m.inspectorCloseRect()
	if !ok || m.pointerShapeAt(closeRect.x, closeRect.y) != pointerHand || m.pointerShapeAt(closeRect.x, closeRect.y+3) != pointerText {
		t.Fatal("close button pointer")
	}
	clickCell(m, closeRect.x+1, closeRect.y)
	if m.inspectorOpen() || m.inspector.itemID != "" {
		t.Fatal("close button did not close")
	}
	screen(m)
	if m.lay.detailW != 0 || m.lay.paneW != 130 || m.lay.mainW != mainColumnWidth(130) {
		t.Fatalf("main pane not restored: %d %d", m.lay.paneW, m.lay.mainW)
	}

	// Esc closes too and does not reach the editor or the run.
	rect = inspectTarget(t, m, false)
	move(m, rect.x, rect.y)
	clickCell(m, rect.x, rect.y)
	if !m.inspectorOpen() {
		t.Fatal("reopen")
	}
	m.update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.inspectorOpen() {
		t.Fatal("Esc did not close")
	}
}

// Below 144 columns the open inspector hides the sidebar; below 96 there is
// none anyway: 80×24 splits 54 + 26.
func TestToolInspectorSplitSizes(t *testing.T) {
	for _, c := range []struct{ w, h, side, main, detail int }{{120, 36, 0, 80, 40}, {80, 24, 0, 54, 26}, {144, 40, 30, 66, 48}} {
		m, _ := inspectorFixture(t, c.w, c.h, false, writeTool())
		rect := inspectTarget(t, m, false)
		move(m, rect.x, rect.y)
		clickCell(m, rect.x, rect.y)
		screen(m)
		if !m.inspectorOpen() || m.lay.sideW != c.side || m.lay.mainW != c.main || m.lay.detailW != c.detail {
			t.Fatalf("%dx%d: side=%d main=%d detail=%d", c.w, c.h, m.lay.sideW, m.lay.mainW, m.lay.detailW)
		}
		checkGeometry(t, m, c.w, c.h)
		if strings.Contains(screen(m), m.toolInspectButton()) {
			t.Fatalf("%dx%d: button left behind under the pointer", c.w, c.h)
		}
	}
}

// Below 60 columns the details replace the main pane and own the keys.
func TestToolInspectorFullscreen(t *testing.T) {
	m, tb := inspectorFixture(t, 50, 24, false, writeTool())
	rect := inspectTarget(t, m, false)
	move(m, rect.x, rect.y)
	clickCell(m, rect.x, rect.y)
	if !m.inspectorFullscreen() {
		t.Fatal("not full screen")
	}
	rows := rowsOf(m)
	if len(rows) != 24 || !strings.HasPrefix(rows[0], "┌") || !strings.HasSuffix(rows[0], "┐") || !strings.HasPrefix(rows[23], "└") {
		t.Fatalf("full-screen frame:\n%s", strings.Join(rows, "\n"))
	}
	if strings.Contains(screen(m), "发送") || m.View().Cursor != nil {
		t.Fatal("editor still visible")
	}
	if hasInspectTarget(m) {
		t.Fatal("button behind the full-screen pane")
	}
	press(t, m, key('x'), key(tea.KeyEnter))
	if tb.editor.Value() != "" {
		t.Fatalf("typing reached the hidden editor: %q", tb.editor.Value())
	}
	wheelAt(m, 10, 10, true)
	if m.inspector.offset != 3 {
		t.Fatal("full-screen wheel")
	}
	// A click anywhere but the close button stays in the pane.
	clickCell(m, 10, 22)
	if !m.inspectorOpen() {
		t.Fatal("click closed the pane")
	}
	press(t, m, key(tea.KeyEscape))
	if m.inspectorOpen() || !strings.Contains(screen(m), "发送") {
		t.Fatal("Esc did not restore the conversation")
	}
}

// Without tool views (a nil provider) built-in tools still open.
func TestToolInspectorWithoutToolViews(t *testing.T) {
	var out []string
	for i := 1; i <= 30; i++ {
		out = append(out, fmt.Sprintf("BIG_LINE_%d", i))
	}
	bash := view.Item{ID: "bash-1", Role: "tool", ToolName: "bash", Arguments: raw(map[string]string{"command": "seq 30"}), HasResult: true, Text: strings.Join(out, "\n")}
	m, tb := inspectorFixture(t, 120, 36, false, bash)
	m.tools = nil
	tb.dirty = true
	rect := inspectTarget(t, m, false)
	move(m, rect.x, rect.y)
	clickCell(m, rect.x, rect.y)
	if !m.inspectorOpen() {
		t.Fatal("not open")
	}
	if !strings.Contains(screen(m), "BIG_LINE_1") {
		t.Fatal("details lack the output")
	}
	for range 5 {
		wheelAt(m, m.lay.detailX+3, 10, true)
	}
	// The transcript card stops at line 8; the details show every line.
	if s := screen(m); !strings.Contains(s, "BIG_LINE_30") || !strings.Contains(s, "/ 34 · 滚轮 · Esc") {
		t.Fatalf("details lack the last line:\n%s", s)
	}
}

// No button on folded cards, under a popup or toast, or on short screens.
func TestToolInspectorButtonHidden(t *testing.T) {
	m, tb := inspectorFixture(t, 120, 36, false, writeTool())
	rect := inspectTarget(t, m, false)

	tb.expanded = false
	tb.dirty = true
	if hasInspectTarget(m) {
		t.Fatal("button on a folded card")
	}
	tb.expanded, tb.dirty = true, true
	inspectTarget(t, m, false)

	m.notice("hello")
	screen(m)
	g := m.lay.toast
	if !g.active {
		t.Fatal("no toast")
	}
	for y := g.y; y < g.y+g.h; y++ {
		for x := g.x; x < g.x+g.w; x++ {
			if _, _, ok := m.toolInspectBlock(m.lay.mainX+x, y); ok {
				t.Fatal("button under the toast")
			}
		}
	}
	m.toast = toast{}

	m.openHelp()
	if hasInspectTarget(m) {
		t.Fatal("button under a popup")
	}
	m.modals = nil

	m.update(tea.WindowSizeMsg{Width: 120, Height: 7})
	if hasInspectTarget(m) {
		t.Fatal("button on a short screen")
	}
	m.update(tea.WindowSizeMsg{Width: 120, Height: 36})
	move(m, rect.x, rect.y)
	if !strings.Contains(screen(m), m.toolInspectButton()) {
		t.Fatal("button gone after restoring")
	}
}

// A Worker batch is inspected per task: the card itself has no button, each
// task row does, and the page is the task's summary.
func TestToolInspectorWorkerTask(t *testing.T) {
	m, tb := inspectorFixture(t, 160, 40, false, workerTool())
	s := screen(m)
	if !strings.Contains(s, "Port cards") || !strings.Contains(s, "Check widths") {
		t.Fatalf("worker card not rendered by the tool views:\n%s", s)
	}
	for y := 0; y < m.height; y++ {
		for x := 0; x < m.width; x++ {
			if b, _, ok := m.toolInspectBlock(x, y); ok && b.InspectorTask == "" {
				t.Fatalf("worker card itself has a button at %d,%d", x, y)
			}
		}
	}
	rect := inspectTarget(t, m, true)
	move(m, rect.x, rect.y)
	if !strings.Contains(screen(m), m.toolInspectButton()) {
		t.Fatal("task button not drawn")
	}
	clickCell(m, rect.x, rect.y)
	if !m.inspectorOpen() || m.inspector.itemID != "w" || m.inspector.task == "" {
		t.Fatalf("task not inspected: %+v", m.inspector)
	}
	s = screen(m)
	if !strings.Contains(s, m.workerReasonText(proto.WorkerTranscriptNotRecorded)) || !strings.Contains(s, "Port cards") {
		t.Fatalf("task summary:\n%s", s)
	}
	// The task vanishes with a reloaded batch: the pane closes.
	tb.snapshot.Items = []view.Item{writeTool()}
	tb.dirty = true
	m.update(tea.MouseMotionMsg{X: 0, Y: 0})
	if m.inspector.itemID != "" {
		t.Fatal("inspector kept after its item disappeared")
	}
}

// The inspector belongs to its tab: switching closes it for good.
func TestToolInspectorClosesOnTabSwitch(t *testing.T) {
	m, d := modelFixture(t)
	m.update(tea.WindowSizeMsg{Width: 160, Height: 40})
	a := focusLive(t, m, d, "a")
	a.snapshot.Items = []view.Item{writeTool()}
	a.expanded, a.follow, a.offset, a.dirty = true, false, 0, true
	rect := inspectTarget(t, m, false)
	move(m, rect.x, rect.y)
	clickCell(m, rect.x, rect.y)
	if !m.inspectorOpen() {
		t.Fatal("not open")
	}
	focusLive(t, m, d, "b")
	if m.inspector.itemID != "" {
		t.Fatal("inspector kept on another tab")
	}
	drain(t, m, focusTab(m, "a"))
	if m.inspectorOpen() {
		t.Fatal("inspector came back with its tab")
	}
}
