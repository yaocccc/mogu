package input

import (
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/rivo/uniseg"
	"github.com/yaocccc/mogu/internal/require"
)

func TestNativeWordPunctuation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ text, want string }{
		{"foo-bar", "foo-"}, {"foo/bar", "foo/"}, {"foo_bar", ""},
		{"\"some/path\"", "\"some/path"}, {"foo...!?", "foo"},
		{"foo bar  ", "foo "}, {"foo-e\u0301", "foo-"},
	} {
		t.Run(tc.text, func(t *testing.T) {
			e := editor()
			e.SetValue(tc.text)
			press(&e, "tui.editor.deleteWordBackward")
			if e.Value() != tc.want {
				t.Fatalf("got %q want %q", e.Value(), tc.want)
			}
			press(&e, "tui.editor.yank")
			if e.Value() != tc.text {
				t.Fatalf("yank got %q", e.Value())
			}
			press(&e, "tui.editor.undo")
			if e.Value() != tc.want {
				t.Fatalf("undo got %q", e.Value())
			}
		})
	}
	e := editor()
	e.SetValue("foo-bar")
	press(&e, "tui.editor.cursorLineStart")
	for _, column := range []int{3, 4, 7} {
		press(&e, "tui.editor.cursorWordRight")
		if e.Area.Column() != column {
			t.Fatalf("right column %d want %d", e.Area.Column(), column)
		}
	}
	for _, column := range []int{4, 3, 0} {
		press(&e, "tui.editor.cursorWordLeft")
		if e.Area.Column() != column {
			t.Fatalf("left column %d want %d", e.Area.Column(), column)
		}
	}
	e.SetValue("foo/bar")
	press(&e, "tui.editor.cursorLineStart")
	press(&e, "tui.editor.deleteWordForward")
	wantValue(t, &e, "/bar")
	press(&e, "tui.editor.deleteWordForward")
	wantValue(t, &e, "bar")
}

func TestWordMultilineAndUnicodeSafety(t *testing.T) {
	t.Parallel()
	got := wordBoundary("one\t two", 8, true)
	require.Thatf(t, got == 5, "tab word boundary: %d", got)
	e := editor()
	e.SetValue("first\nsecond")
	press(&e, "tui.editor.cursorWordLeft")
	if e.Area.Line() != 1 || e.Area.Column() != 0 {
		t.Fatal(e.snapshot())
	}
	press(&e, "tui.editor.cursorWordLeft")
	if e.Area.Line() != 0 || e.Area.Column() != 0 {
		t.Fatal(e.snapshot())
	}
	for _, text := range []string{"中文路径/你好", "hello-e\u0301", "foo-👨‍👩‍👧‍👦", "你好 世界", "é\u0301—世界", "\u06001א", "a\u0600中ई"} {
		boundaries := map[int]bool{0: true}
		g := uniseg.NewGraphemes(text)
		n := 0
		for g.Next() {
			n += utf8.RuneCountInString(g.Str())
			boundaries[n] = true
		}
		for pos := 0; pos < n; {
			next := wordBoundary(text, pos, false)
			require.Thatf(t, next > pos && boundaries[next], "%q forward %d -> %d splits grapheme/no progress", text, pos, next)
			pos = next
		}
		for pos := n; pos > 0; {
			next := wordBoundary(text, pos, true)
			require.Thatf(t, next < pos && boundaries[next], "%q backward %d -> %d splits grapheme/no progress", text, pos, next)
			pos = next
		}
	}
}

func TestDeleteWordKeepsPrependWithBase(t *testing.T) {
	t.Parallel()
	for _, direction := range []string{"Backward", "Forward"} {
		e := editor()
		e.SetValue("\u06001")
		if direction == "Forward" {
			press(&e, "tui.editor.cursorLineStart")
		}
		press(&e, "tui.editor.deleteWord"+direction)
		if got := e.Value(); got != "" {
			t.Errorf("%s left part of a cluster: %q", direction, got)
		}
	}
}

func TestUnlimitedMultilinePasteUndoYank(t *testing.T) {
	t.Parallel()
	e := editor()
	content := strings.Repeat("line 你好\n", 160) + "last"
	e.Update("", tea.PasteMsg{Content: content})
	if e.Value() != content || e.Area.LineCount() != 161 {
		t.Fatalf("paste truncated: %d lines", e.Area.LineCount())
	}
	if e.Area.Height() != 4 {
		t.Fatalf("viewport changed: %d", e.Area.Height())
	}
	press(&e, "tui.editor.deleteWordBackward")
	require.That(t, e.Value() == strings.TrimSuffix(content, "last"), "delete changed earlier lines")
	press(&e, "tui.editor.undo")
	require.That(t, e.Value() == content, "undo restore truncated")
	press(&e, "tui.editor.undo")
	require.That(t, e.Value() == "", "paste undo failed")
	// A multiline kill may come from sequential kills or a prior draft; yank and
	// yank-pop restoration must not reintroduce Bubbles' legacy 99-line limit.
	e.state.kills = []string{content, "short"}
	press(&e, "tui.editor.yank")
	require.That(t, e.Value() == content, "yank truncated")
	press(&e, "tui.editor.yankPop")
	require.That(t, e.Value() == "short", "yank-pop failed")
	press(&e, "tui.editor.undo")
	require.That(t, e.Value() == content, "yank-pop undo truncated")
	e.SetValue(content)
	require.That(t, e.Value() == content, "external value truncated")
}
