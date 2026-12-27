package tui

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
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
	return selectionCellIn(t, m, text, top, -1)
}

// selectionCellIn is cellFrom right of column left.
func selectionCellIn(t *testing.T, m *Model, text string, top, left int) (int, int) {
	t.Helper()
	for y, row := range rowsOf(m) {
		if i := strings.Index(row, text); i >= 0 && y >= top && ansi.StringWidth(row[:i]) > left {
			return ansi.StringWidth(row[:i]), y
		}
	}
	t.Fatalf("%q not on screen:\n%s", text, screen(m))
	return 0, 0
}

// selectionDrag presses at (x0, y0), drags to (x1, y1) and returns what the
// release there copies.
func selectionDrag(t *testing.T, m *Model, x0, y0, x1, y1 int) (string, bool) {
	t.Helper()
	pressAt(m, x0, y0)
	dragAt(m, x1, y1)
	return clipboard(t, releaseAt(m, x1, y1))
}

func selectionFixture(t *testing.T) (*Model, *tab) {
	t.Helper()
	items := []view.Item{
		{ID: "u", Role: "user", Text: "question"},
		{ID: "a", Role: "assistant", Text: "alpha beta gamma\n\n    indented 界é👩‍💻 tail"},
	}
	m, tb := inspectorFixture(t, 120, 30, items...)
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
	require.Thatf(t, ok && again == want && tb.editor.Value() == "my draft", "Ctrl+C with a selection: %q, draft %q", again, tb.editor.Value())
	typeText(t, m, "!")
	require.That(t, !m.sel.active() && tb.editor.Value() == "my draft!" && !strings.Contains(m.View().Content, "\x1b[7m"), "typing did not end the selection")
	m.update(key('c', tea.ModCtrl))
	require.That(t, tb.editor.Value() == "", "Ctrl+C without a selection no longer clears")
}

func TestTranscriptSelectionSnapsGraphemesBackward(t *testing.T) {
	m, _ := selectionFixture(t)
	x, y := cellOf(t, m, "界")
	ix, _ := cellOf(t, m, "indented")
	// Drag backward from the right half of 界 to the left of "indented".
	got, _ := selectionDrag(t, m, x+1, y, ix, y)
	require.Thatf(t, got == "indented 界", "backward selection %q", got)
	// A drag across the bubble's rows never copies its frame or padding.
	ax, ay := cellOf(t, m, "alpha")
	got, _ = selectionDrag(t, m, ax-2, ay-1, m.lay.mainX+m.lay.mainW-1, ay+3)
	require.Thatf(t, got == "alpha beta gamma\n\nindented 界é👩‍💻 tail", "frame copied: %q", got)
}

func TestDragNeverFoldsAndClickFoldsOnRelease(t *testing.T) {
	m, tb := inspectorFixture(t, 160, 40, writeTool())
	x, y := cellOf(t, m, "line-30")
	pressAt(m, x, y)
	require.That(t, len(tb.folds) == 0, "a press folded the card")
	dragAt(m, x+7, y+1)
	got, _ := clipboard(t, releaseAt(m, x+7, y+1))
	require.Thatf(t, len(tb.folds) == 0 && strings.HasPrefix(got, "line-30 longlong") && strings.Contains(got, "\n") && strings.HasSuffix(got, "line-31"), "drag folded or copied %q", got)
	pressAt(m, x, y)
	require.That(t, len(tb.folds) == 0, "folded on press")
	_, ok := clipboard(t, releaseAt(m, x, y))
	require.Thatf(t, !(ok) && len(tb.folds) == 1, "an unmoved click must fold and not copy (folds %v)", tb.folds)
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
	again, _ := clipboard(t, m.update(key('c', tea.ModCtrl)))
	require.Thatf(t, again == "alpha", "selection lost after a rebuild: %q", again)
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
	require.Thatf(t, m.lay.editorRows >= 3, "editor rows %d", m.lay.editorRows)
	x0, y0 := cellFrom(t, m, "first", m.lay.editorTop)
	ex, ey := cellFrom(t, m, "end", m.lay.editorTop)
	// From "line…" past the text: through the trailing spaces.
	got, ok := selectionDrag(t, m, x0+6, y0, ex+20, ey)
	want := draft[6:]
	require.Thatf(t, ok && got == want, "editor copy %q, want %q", got, want)
	require.That(t, tb.editor.Value() == draft && tb.editor.Area.Line() == row && tb.editor.Area.Column() == col, "copy moved the caret or changed the draft")
	require.That(t, strings.Contains(m.View().Content, "\x1b[7m"), "no highlight in the input box")
	again, _ := clipboard(t, m.update(key('c', tea.ModCtrl)))
	require.That(t, again == want && tb.editor.Value() == draft, "Ctrl+C did not copy the draft selection")
	// Backward, inside one wrapped row, with a wide grapheme at the end.
	wx, wy := cellFrom(t, m, "界", m.lay.editorTop)
	bx, _ := cellFrom(t, m, "第二行", m.lay.editorTop)
	if got, _ := selectionDrag(t, m, wx+1, wy, bx+2, wy); got != "二行 界" {
		t.Fatalf("backward copy %q", got)
	}
	// Typing ends the selection and edits normally; it never replaces it.
	press(t, m, key(tea.KeyEnd))
	typeText(t, m, "Z")
	require.Thatf(t, !m.sel.active() && tb.editor.Value() == strings.Replace(draft, "  \n", "  Z\n", 1), "draft after typing %q", tb.editor.Value())
}

func TestEditorPlaceholderAndFrameAreNotSelectable(t *testing.T) {
	m, tb := selectionFixture(t)
	tb.editor.SetValue("")
	screen(m)
	x, y := cellOf(t, m, "输入消息…")
	_, ok := selectionDrag(t, m, x, y, x+8, y)
	require.That(t, !(ok) && !(m.sel.active()), "placeholder was selectable")
	tb.editor.SetValue("abc")
	screen(m)
	// The frame's border column and the footer row start nothing.
	pressAt(m, m.lay.mainX, m.lay.editorTop+1)
	require.That(t, !m.sel.active(), "border started a selection")
	pressAt(m, m.lay.mainX+3, m.lay.editorTop+m.lay.editorRows+2)
	require.That(t, !m.sel.active(), "footer started a selection")
}

func TestInspectorDragCopiesDetails(t *testing.T) {
	m, tb := inspectorFixture(t, 160, 40, writeTool())
	clickInspectTarget(t, m, false)
	require.That(t, m.inspectorOpen(), "inspector not open")
	screen(m)
	left, _ := m.inspectorBounds()
	x, y := selectionCellIn(t, m, "line-02", 0, left-1)
	got, _ := selectionDrag(t, m, x, y, x+6, y)
	require.Thatf(t, got == "line-02", "inspector copy %q", got)
	require.That(t, strings.Contains(m.View().Content, "\x1b[7m") && m.inspectorOpen() && len(tb.folds) == 0, "inspector selection not shown or closed the pane")
	press(t, m, key(tea.KeyEscape))
	require.That(t, !m.sel.active(), "closing the pane kept its selection")
}

func TestTranscriptClickOnFirstVisibleRow(t *testing.T) {
	m, tb := inspectorFixture(t, 160, 24, view.Item{ID: "a", Role: "assistant", Text: strings.Repeat("line\n\n", 40)})
	tb.offset, tb.follow = 0, false
	screen(m)
	top := m.lay.bodyTop
	x, y := cellFrom(t, m, "line", top+2)
	tb.offset = y - top
	screen(m)

	pressAt(m, x+2, top)
	require.That(t, m.sel.dragging)
	got, copied := clipboard(t, releaseAt(m, x+2, top))
	require.Thatf(t, !copied && !m.sel.active() && tb.offset == y-top, "click copied %q, offset %d -> %d", got, y-top, tb.offset)

	pressAt(m, x+2, top)
	dragAt(m, x+2, top-1)
	require.That(t, tb.offset == y-top-1, "drag above the transcript did not scroll")
}

func TestTranscriptDragScrollsAtTheEdge(t *testing.T) {
	var long []string
	for i := range 60 {
		long = append(long, "row "+itoa(i))
	}
	m, tb := inspectorFixture(t, 160, 24, view.Item{ID: "a", Role: "assistant", Text: strings.Join(long, "\n\n")})
	tb.offset, tb.follow = 0, false
	screen(m)
	x, y := cellOf(t, m, "row 0")
	pressAt(m, x, y)
	below := m.lay.bodyTop + m.lay.bodyHeight
	for range 3 {
		dragAt(m, x, below)
	}
	require.Thatf(t, tb.offset == 3, "offset %d after dragging past the bottom", tb.offset)
	got, _ := clipboard(t, releaseAt(m, x, below))
	require.Thatf(t, strings.HasPrefix(got, "row 0\n") && strings.Count(got, "\n") >= m.lay.bodyHeight, "edge selection %q", got)
	// Opening an overlay or switching tabs ends the selection.
	m.update(key('n', tea.ModCtrl))
	screen(m)
	require.That(t, !m.sel.active(), "tab switch kept the selection")
}
