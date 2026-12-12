package tui

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func pressAt(m *Model, x, y int) tea.Cmd {
	return m.update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: y})
}
func dragAt(m *Model, x, y int) tea.Cmd {
	return m.update(tea.MouseMotionMsg{Button: tea.MouseLeft, X: x, Y: y})
}
func releaseAt(m *Model, x, y int) tea.Cmd {
	return m.update(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: x, Y: y})
}

// clipboard returns the text a command sets with tea.SetClipboard, or "".
func clipboard(t *testing.T, cmd tea.Cmd) (string, bool) {
	t.Helper()
	var found []string
	var walk func(tea.Cmd)
	walk = func(c tea.Cmd) {
		if c == nil {
			return
		}
		switch v := c().(type) {
		case tea.BatchMsg:
			for _, x := range v {
				walk(x)
			}
		default:
			if r := reflect.ValueOf(v); r.IsValid() && reflect.TypeOf(v).Name() == "setClipboardMsg" {
				found = append(found, r.String())
			}
		}
	}
	walk(cmd)
	require.Thatf(t, len(found) <= 1, "several clipboard writes: %q", found)
	if len(found) == 0 {
		return "", false
	}
	return found[0], true
}

// osc52 runs cmd in a real Bubble Tea program and returns what it wrote.
func osc52(t *testing.T, cmd tea.Cmd) string {
	t.Helper()
	var out bytes.Buffer
	p := tea.NewProgram(stub{tea.Sequence(cmd, tea.Quit)}, tea.WithInput(nil), tea.WithOutput(&out), tea.WithoutRenderer())
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		p.Kill()
		t.Fatal("program did not finish")
	}
	return out.String()
}

type stub struct{ init tea.Cmd }

func (s stub) Init() tea.Cmd                       { return s.init }
func (s stub) Update(tea.Msg) (tea.Model, tea.Cmd) { return s, nil }
func (s stub) View() tea.View                      { return tea.NewView("") }

// cellOf finds text on screen: its row and first display cell.
func cellOf(t *testing.T, m *Model, text string) (int, int) {
	t.Helper()
	return cellFrom(t, m, text, 0)
}

// cellFrom is cellOf from row top down.
func cellFrom(t *testing.T, m *Model, text string, top int) (int, int) {
	t.Helper()
	for y, row := range rowsOf(m) {
		if i := strings.Index(row, text); i >= 0 && y >= top {
			return ansi.StringWidth(row[:i]), y
		}
	}
	t.Fatalf("%q not on screen:\n%s", text, screen(m))
	return 0, 0
}

func selectionFixture(t *testing.T) (*Model, *tab) {
	t.Helper()
	items := []view.Item{
		{ID: "u", Role: "user", Text: "question"},
		{ID: "a", Role: "assistant", Text: "alpha beta gamma\n\n    indented 界é👩‍💻 tail"},
	}
	m, tb := inspectorFixture(t, 120, 30, false, items...)
	tb.follow = true
	screen(m)
	return m, tb
}

func TestTranscriptDragCopiesAndHighlights(t *testing.T) {
	m, tb := selectionFixture(t)
	typeText(t, m, "my draft")
	x0, y0 := cellOf(t, m, "beta")
	x1, y1 := cellOf(t, m, "tail")
	require.That(t, pressAt(m, x0, y0) == nil && m.sel.dragging, "press on text did not start a selection")
	dragAt(m, x1, y1)
	require.That(t, strings.Contains(m.View().Content, "\x1b[7m"), "no highlight while dragging")
	cmd := releaseAt(m, x1+3, y1)
	got, ok := clipboard(t, cmd)
	want := "beta gamma\n\nindented 界é👩‍💻 tail" // as displayed: Markdown drops the indent
	require.Thatf(t, ok && got == want, "copied %q, want %q", got, want)
	require.That(t, strings.Contains(osc52(t, cmd), ansi.SetSystemClipboard(want)), "copy is not written as OSC 52")
	require.That(t, !tb.follow && tb.editor.Value() == "my draft", "selection followed the end or changed the draft")
	mustContain(t, m, "已复制")
	// The highlight stays after the release and matches what was copied.
	var lit []string
	for _, row := range strings.Split(m.View().Content, "\n") {
		if i := strings.Index(row, "\x1b[7m"); i >= 0 {
			j := strings.Index(row[i:], "\x1b[27m")
			lit = append(lit, ansi.Strip(row[i:i+j]))
		}
	}
	require.Thatf(t, strings.Join(lit, "|") == "beta gamma|indented 界é👩‍💻 tail", "highlight %q", lit)
	// Ctrl+C copies again instead of clearing the draft; another key ends
	// the selection and types as usual.
	again, ok := clipboard(t, m.update(key('c', tea.ModCtrl)))
	if !ok || again != want || tb.editor.Value() != "my draft" {
		t.Fatalf("Ctrl+C with a selection: %q, draft %q", again, tb.editor.Value())
	}
	typeText(t, m, "!")
	require.That(t, !m.sel.active() && tb.editor.Value() == "my draft!" && !strings.Contains(m.View().Content, "\x1b[7m"), "typing did not end the selection")
	m.update(key('c', tea.ModCtrl))
	require.That(t, tb.editor.Value() == "", "Ctrl+C without a selection no longer clears")
}

func TestTranscriptSelectionSnapsGraphemesBackward(t *testing.T) {
	m, _ := selectionFixture(t)
	x, y := cellOf(t, m, "界")
	// Drag backward from the right half of 界 to the left of "indented".
	pressAt(m, x+1, y)
	ix, _ := cellOf(t, m, "indented")
	dragAt(m, ix, y)
	got, _ := clipboard(t, releaseAt(m, ix, y))
	require.Thatf(t, got == "indented 界", "backward selection %q", got)
	// A drag across the bubble's rows never copies its frame or padding.
	ax, ay := cellOf(t, m, "alpha")
	pressAt(m, ax-2, ay-1)
	dragAt(m, m.lay.mainX+m.lay.mainW-1, ay+3)
	got, _ = clipboard(t, releaseAt(m, m.lay.mainX+m.lay.mainW-1, ay+3))
	require.Thatf(t, got == "alpha beta gamma\n\nindented 界é👩‍💻 tail\n", "frame copied: %q", got)
}

func TestDragNeverFoldsAndClickFoldsOnRelease(t *testing.T) {
	m, tb := inspectorFixture(t, 160, 40, false, writeTool())
	x, y := cellOf(t, m, "line-30")
	pressAt(m, x, y)
	require.That(t, len(tb.folds) == 0, "a press folded the card")
	dragAt(m, x+7, y+1)
	got, _ := clipboard(t, releaseAt(m, x+7, y+1))
	if len(tb.folds) != 0 || !strings.HasPrefix(got, "line-30 longlong") || !strings.Contains(got, "\n") || !strings.HasSuffix(got, "line-31") {
		t.Fatalf("drag folded or copied %q", got)
	}
	pressAt(m, x, y)
	require.That(t, len(tb.folds) == 0, "folded on press")
	if _, ok := clipboard(t, releaseAt(m, x, y)); ok || len(tb.folds) != 1 {
		t.Fatalf("an unmoved click must fold and not copy (folds %v)", tb.folds)
	}
	// Shift is the terminal's own selection.
	m.update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: y, Mod: tea.ModShift})
	require.That(t, !m.sel.active(), "shift press started a selection")
}

func TestTranscriptSelectionSurvivesStreaming(t *testing.T) {
	m, tb := selectionFixture(t)
	x0, y0 := cellOf(t, m, "alpha")
	pressAt(m, x0, y0)
	dragAt(m, x0+4, y0)
	before := screen(m)
	// New output arrives while the button is held: the screen is frozen.
	tb.snapshot.Items = append(tb.snapshot.Items, view.Item{ID: "a2", Role: "assistant", Text: "LATE OUTPUT"})
	tb.dirty = true
	require.That(t, screen(m) == before, "document changed under a held selection")
	got, _ := clipboard(t, releaseAt(m, x0+4, y0))
	require.Thatf(t, got == "alpha", "copied %q", got)
	// After the release the document catches up; unchanged rows keep the
	// selection, so Ctrl+C still copies it.
	mustContain(t, m, "LATE OUTPUT")
	if again, _ := clipboard(t, m.update(key('c', tea.ModCtrl))); again != "alpha" {
		t.Fatalf("selection lost after a rebuild: %q", again)
	}
	// A resize, a tab switch or an overlay ends it.
	m.update(tea.WindowSizeMsg{Width: 121, Height: 30})
	require.That(t, !m.sel.active(), "resize kept the selection")
}

func TestEditorDragCopiesDraft(t *testing.T) {
	m, tb := selectionFixture(t)
	draft := "first line with words that should soft wrap around the narrow input box  \n第二行 界é👩‍💻 end  "
	tb.editor.SetValue(draft)
	tb.editor.Area.MoveToBegin()
	screen(m)
	row, col := tb.editor.Area.Line(), tb.editor.Area.Column()
	// Narrow input box: soft-wrap the first line.
	m.update(tea.WindowSizeMsg{Width: 50, Height: 30})
	screen(m)
	if m.lay.editorRows < 3 {
		t.Fatalf("editor rows %d", m.lay.editorRows)
	}
	x0, y0 := cellFrom(t, m, "first", m.lay.editorTop)
	pressAt(m, x0+6, y0) // "line…"
	ex, ey := cellFrom(t, m, "end", m.lay.editorTop)
	dragAt(m, ex+20, ey) // past the text: through the trailing spaces
	cmd := releaseAt(m, ex+20, ey)
	got, ok := clipboard(t, cmd)
	want := draft[6:]
	require.Thatf(t, ok && got == want, "editor copy %q, want %q", got, want)
	require.That(t, tb.editor.Value() == draft && tb.editor.Area.Line() == row && tb.editor.Area.Column() == col, "copy moved the caret or changed the draft")
	require.That(t, strings.Contains(m.View().Content, "\x1b[7m"), "no highlight in the input box")
	if again, _ := clipboard(t, m.update(key('c', tea.ModCtrl))); again != want || tb.editor.Value() != draft {
		t.Fatal("Ctrl+C did not copy the draft selection")
	}
	// Backward, inside one wrapped row, with a wide grapheme at the end.
	wx, wy := cellFrom(t, m, "界", m.lay.editorTop)
	pressAt(m, wx+1, wy)
	bx, _ := cellFrom(t, m, "第二行", m.lay.editorTop)
	dragAt(m, bx+2, wy)
	if got, _ := clipboard(t, releaseAt(m, bx+2, wy)); got != "二行 界" {
		t.Fatalf("backward copy %q", got)
	}
	// Typing ends the selection and edits normally; it never replaces it.
	press(t, m, key(tea.KeyEnd))
	typeText(t, m, "Z")
	if m.sel.active() || tb.editor.Value() != strings.Replace(draft, "  \n", "  Z\n", 1) {
		t.Fatalf("draft after typing %q", tb.editor.Value())
	}
}

func TestEditorPlaceholderAndFrameAreNotSelectable(t *testing.T) {
	m, tb := selectionFixture(t)
	tb.editor.SetValue("")
	screen(m)
	x, y := cellOf(t, m, "给 pi 发消息")
	pressAt(m, x, y)
	dragAt(m, x+8, y)
	if _, ok := clipboard(t, releaseAt(m, x+8, y)); ok || m.sel.active() {
		t.Fatal("placeholder was selectable")
	}
	tb.editor.SetValue("abc")
	screen(m)
	// The frame's border column and the footer row start nothing.
	pressAt(m, m.lay.mainX, m.lay.editorTop+1)
	require.That(t, !m.sel.active(), "border started a selection")
	pressAt(m, m.lay.mainX+3, m.lay.editorTop+m.lay.editorRows+2)
	require.That(t, !m.sel.active(), "footer started a selection")
}

func TestInspectorDragCopiesDetails(t *testing.T) {
	m, tb := inspectorFixture(t, 160, 40, false, writeTool())
	rect := inspectTarget(t, m, false)
	move(m, rect.x, rect.y)
	clickCell(m, rect.x, rect.y)
	require.That(t, m.inspectorOpen(), "inspector not open")
	screen(m)
	left, _ := m.inspectorBounds()
	var x, y int
	for i, row := range rowsOf(m) {
		if j := strings.Index(row, "line-02"); j >= 0 && ansi.StringWidth(row[:j]) >= left {
			x, y = ansi.StringWidth(row[:j]), i
			break
		}
	}
	if y == 0 {
		t.Fatalf("no detail row:\n%s", screen(m))
	}
	pressAt(m, x, y)
	dragAt(m, x+6, y)
	got, _ := clipboard(t, releaseAt(m, x+6, y))
	require.Thatf(t, got == "line-02", "inspector copy %q", got)
	require.That(t, strings.Contains(m.View().Content, "\x1b[7m") && m.inspectorOpen() && len(tb.folds) == 0, "inspector selection not shown or closed the pane")
	press(t, m, key(tea.KeyEscape))
	require.That(t, !m.sel.active(), "closing the pane kept its selection")
}

func TestWorkerPageDragSkipsFrames(t *testing.T) {
	m, _, _, script := workerSession(t, 160, 40)
	script.then(reply(proto.WorkerTranscript{ID: "rec", Revision: 1, Items: childItems(2), Model: "test/fixture-worker", Ended: true}))
	x, y := taskRowCell(t, m)
	clickDrain(t, m, x, y)
	screen(m)
	left, _ := m.inspectorBounds()
	var sx, sy int
	for i, row := range rowsOf(m) {
		if j := strings.Index(row, "CHILD_REPLY_0"); j >= 0 && ansi.StringWidth(row[:j]) > left {
			sx, sy = ansi.StringWidth(row[:j]), i
			break
		}
	}
	if sy == 0 {
		t.Fatalf("no child reply:\n%s", screen(m))
	}
	pressAt(m, sx, sy)
	dragAt(m, left+m.lay.detailW-3, sy+4)
	got, _ := clipboard(t, releaseAt(m, left+m.lay.detailW-3, sy+4))
	require.Thatf(t, strings.HasPrefix(got, "CHILD_REPLY_0") && !strings.ContainsAny(got, "│╭╮╰╯"), "recording copy %q", got)
}

func TestTranscriptDragScrollsAtTheEdge(t *testing.T) {
	var long []string
	for i := range 60 {
		long = append(long, "row "+itoa(i))
	}
	m, tb := inspectorFixture(t, 160, 24, false, view.Item{ID: "a", Role: "assistant", Text: strings.Join(long, "\n\n")})
	tb.offset, tb.follow = 0, false
	screen(m)
	x, y := cellOf(t, m, "row 0")
	pressAt(m, x, y)
	below := m.lay.bodyTop + m.lay.bodyHeight
	for range 3 {
		dragAt(m, x, below)
	}
	if tb.offset != 3 {
		t.Fatalf("offset %d after dragging past the bottom", tb.offset)
	}
	got, _ := clipboard(t, releaseAt(m, x, below))
	require.Thatf(t, strings.HasPrefix(got, "row 0\n") && strings.Count(got, "\n") >= m.lay.bodyHeight, "edge selection %q", got)
	// Opening an overlay or switching tabs ends the selection.
	m.update(key('n', tea.ModCtrl))
	screen(m)
	require.That(t, !m.sel.active(), "tab switch kept the selection")
}
