package input

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/require"
)

func TestResizeClearsInitialNewlineScroll(t *testing.T) {
	t.Parallel()
	e := New()
	e.Area.Focus()
	e.SetValue("first line")
	e.Resize(30, 1)
	e.Update("tui.input.newLine", tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	e.Resize(30, 2)
	if e.Area.Height() != 2 || e.Area.ScrollYOffset() != 0 {
		t.Fatalf("initial newline height=%d offset=%d", e.Area.Height(), e.Area.ScrollYOffset())
	}
	require.That(t, e.Value() == "first line\n" && e.Area.Line() == 1 && e.Area.Column() == 0, "resize changed initial newline content or cursor")
}

func TestResizeUsesNativeWordWrap(t *testing.T) {
	t.Parallel()
	e := New()
	e.Area.Focus()
	e.SetValue("123456789012345 123456789012345 123456789012345")
	e.Resize(30, 7)
	if e.Area.Height() != 3 || e.Area.ScrollYOffset() != 0 {
		t.Fatalf("native word-wrap height=%d offset=%d", e.Area.Height(), e.Area.ScrollYOffset())
	}
	text := strings.Repeat("界e\u0301👩‍💻 ", 8)
	e.SetValue(text)
	row, col := e.Area.Line(), e.Area.Column()
	e.Resize(20, 7)
	require.That(t, e.Value() == text && e.Area.Line() == row && e.Area.Column() == col && e.Area.Height() > 1, "Unicode reflow changed content/cursor or failed to wrap")
	for _, line := range strings.Split(e.Area.View(), "\n") {
		require.Thatf(t, ansi.StringWidth(line) <= 20, "wide Unicode row: %q", line)
	}
}

func TestResizePreservesUnlimitedContentAndCursor(t *testing.T) {
	t.Parallel()
	e := New()
	e.Area.Focus()
	e.Resize(40, 4)
	content := strings.Repeat("a line\n", 160) + "tail"
	e.Update("", tea.PasteMsg{Content: content})
	e.Resize(40, 4)
	require.That(t, e.Value() == content && e.Area.LineCount() == 161, "input was truncated")
	row, col := e.Area.Line(), e.Area.Column()
	e.Resize(25, 3)
	require.That(t, e.Area.Line() == row && e.Area.Column() == col && e.Area.Height() == 3, "resize moved cursor or violated height")
	require.That(t, e.Area.ScrollYOffset() != 0, "long content should scroll inside its bounded view")
	e.Update("tui.editor.undo", tea.KeyPressMsg{})
	e.Resize(25, 3)
	require.That(t, e.Value() == "" && e.Area.ScrollYOffset() == 0 && e.Area.Height() == 1, "undo did not restore empty, unscrolled editor")
}
