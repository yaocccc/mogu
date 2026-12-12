package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// hover moves the pointer like a terminal motion report and returns the
// OSC 22 shape the model now shows.
func hover(m *Model, x, y int) string {
	screen(m) // hit tests use the last frame, like clicks do
	m.Update(tea.MouseMotionMsg{X: x, Y: y})
	return m.pointerShape
}

func wantShape(t *testing.T, m *Model, x, y int, want, where string) {
	t.Helper()
	if got := hover(m, x, y); got != want {
		t.Fatalf("%s (%d,%d): pointer %q, want %q", where, x, y, got, want)
	}
}

func TestPointerOverDeleteButtons(t *testing.T) { bothSides(t, testPointerOverDelete) }

func testPointerOverDelete(t *testing.T, right bool) {
	m, d := wideFixture(t)
	m.opts.SidebarRight = right
	focusLive(t, m, d, "a")
	m.recent = []proto.SessionSummary{{File: "/sessions/old.jsonl", Name: "Old talk", Modified: 1}}
	_, layout := sideLayout(m)
	wantShape(t, m, m.sideX()+3, layout.HistoryStart, pointerHand, "history row")
	box, ok := m.sidebarTooltipBox()
	require.That(t, ok, "no tooltip")
	dx, dy, dw := box.deleteRect()
	for x := dx; x < dx+dw; x++ {
		wantShape(t, m, x, dy, pointerHand, "tooltip 删除")
	}
	require.That(t, strings.Contains(screen(m), "删除"), "delete button not shown")
	// The project ⋯ menu's 删除 action.
	projectDaemon(d, []proto.Project{{Name: "alpha", Cwd: "/a"}, {Name: "project", Cwd: "/project"}})
	drain(t, m, m.call(request{method: proto.MethodProjectsList}, nil))
	drain(t, m, m.openProjectPicker())
	screen(m)
	b := m.pickerBox()
	m.picker.more = b.start
	x, y, w := b.moreRect(b.start)
	require.That(t, w != 0, "no ⋯ menu room")
	del := y + 2 // projectActions: 置顶, 重命名, 删除
	require.Thatf(t, strings.Contains(ansi.Strip(strings.Split(screen(m), "\n")[del]), "删除"), "row %d is not the delete action", del)
	require.That(t, b.moreActionAt(b.start, x+1, del) == 2, "hit test does not resolve the delete action")
	wantShape(t, m, x+1, del, pointerHand, "project 删除")
	outside := b.x + b.width + 2
	if right {
		outside = b.x - 3
	}
	wantShape(t, m, outside, b.y+b.height+1, pointerText, "outside the dropdown")
	m.picker = nil
	// The delete confirmation popup: its body is a target, outside is not.
	m.push(m.confirm("", "删除会话", "永久删除？", func(*Model) tea.Cmd { return nil }))
	screen(m)
	g := m.lay.popup
	wantShape(t, m, m.lay.mainX+g.x+1, g.y+g.optionY, pointerHand, "confirm option")
	wantShape(t, m, m.lay.mainX+g.x+1, max(0, g.y-2), pointerText, "above the popup")
}

func TestPointerRulesFollowPiGoui(t *testing.T) { bothSides(t, testPointerRules) }

func testPointerRules(t *testing.T, right bool) {
	m, d := wideFixture(t)
	m.opts.SidebarRight = right
	focusLive(t, m, d, "a")
	m.recent = []proto.SessionSummary{{File: "/sessions/old.jsonl", Name: "Old talk", Modified: 1}}
	ctx, layout := sideLayout(m)
	sx := m.sideX() + 3
	wantShape(t, m, sx, layout.ProjectRow, pointerHand, "project header")
	if ctx.ProjectCwd != "" {
		wantShape(t, m, sx, layout.ProjectRow+1, pointerHand, "project path")
	}
	wantShape(t, m, sx, layout.OpenStart, pointerHand, "session title")
	wantShape(t, m, sx, layout.OpenStart+1, pointerHand, "session details")
	wantShape(t, m, sx, layout.NewRow, pointerHand, "+ New session")
	// Blank sidebar rows are text; the sidebar border resizes it. On the
	// footer only the daemon selector is a target; the old settings cell is text.
	wantShape(t, m, sx, m.height-2, pointerText, "blank sidebar row")
	start, inner := m.sideContent()
	wantShape(t, m, start, m.height-1, pointerHand, "daemon button")
	wantShape(t, m, start+inner-1, m.height-1, pointerText, "former settings cell")
	wantShape(t, m, start+inner/2, m.height-1, pointerText, "footer gap")
	border := m.sideX() + m.lay.sideW - 1
	if right {
		border = m.sideX()
	}
	wantShape(t, m, border, layout.ProjectRow, pointerResize, "sidebar border")
	// Main pane: transcript blank space and the editor are text, the footer
	// model is a target.
	mx := m.lay.mainX
	wantShape(t, m, mx+5, 1, pointerText, "transcript")
	wantShape(t, m, mx+5, m.lay.editorTop+1, pointerText, "editor")
	if r := m.lay.model; r.w > 0 {
		wantShape(t, m, mx+r.x, r.y, pointerHand, "footer model")
	} else {
		t.Fatal("footer model target missing")
	}
	wantShape(t, m, -1, 0, pointerText, "off screen")
}

func TestPointerEmitsOSC22OnlyOnChangeAndResetsOnQuit(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	require.That(t, m.updatePointer() == nil, "pointer shape sent before any mouse event")
	_, layout := sideLayout(m)
	m.side.pointerKnown, m.side.pointerX, m.side.pointerY = true, m.sideX()+3, layout.NewRow
	cmd := m.updatePointer()
	require.That(t, cmd != nil, "no OSC 22 for a new shape")
	if msg, ok := cmd().(tea.RawMsg); !ok || msg.Msg != ansi.SetPointerShape(pointerHand) {
		t.Fatalf("unexpected command result %#v", cmd())
	}
	require.That(t, m.updatePointer() == nil, "unchanged shape sent again")
	quit := m.quit()
	require.That(t, m.pointerShape == pointerDefault && quit != nil, "quit did not restore the default pointer")
	require.That(t, m.updatePointer() == nil, "a shape was sent after the reset on quit")
	// Without any pointer change, quitting needs no reset.
	m2, _ := wideFixture(t)
	if msg := m2.quit()(); msg != tea.Quit() {
		t.Fatalf("plain quit expected, got %#v", msg)
	}
}

func TestQuitPathsResetThePointer(t *testing.T) {
	m, _ := wideFixture(t)
	m.pointerShape = pointerHand
	typeText(t, m, "/quit")
	cmd := m.update(key(tea.KeyEnter))
	require.That(t, m.pointerShape == pointerDefault && m.quitting && cmd != nil, "/quit did not reset the pointer")
}

func TestPointerRecomputedAfterDisconnect(t *testing.T) {
	m, d := wideFixture(t)
	focusLive(t, m, d, "a")
	m.push(m.confirm("", "删除会话", "永久删除？", func(*Model) tea.Cmd { return nil }))
	screen(m)
	g := m.lay.popup
	x, y := m.lay.mainX+g.x+1, g.y+g.optionY
	wantShape(t, m, x, y, pointerHand, "confirm option")
	// The connection drops: popups close and the shape follows at once,
	// before any further mouse motion.
	m.Update(wireMsg{gen: m.generation, closed: true})
	if m.top() != nil || m.pointerShape != pointerText {
		t.Fatalf("pointer %q after disconnect, popup %v", m.pointerShape, m.top() != nil)
	}
}
