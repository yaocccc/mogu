package input

import (
	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/require"
	"testing"
)

func editor() Editor            { e := New(); e.Area.SetWidth(60); e.Area.SetHeight(4); e.Area.Focus(); return e }
func press(e *Editor, a string) { e.Update(a, tea.KeyPressMsg{}) }
func wantValue(t *testing.T, e *Editor, want string) {
	t.Helper()
	require.Thatf(t, e.Value() == want, "value %q, want %q", e.Value(), want)
}
func TestTypingUndoPaste(t *testing.T) {
	t.Parallel()
	e := editor()
	for _, s := range []string{"你", "好", "🌍"} {
		e.Update("", tea.KeyPressMsg{Text: s})
	}
	wantValue(t, &e, "你好🌍")
	press(&e, "tui.editor.undo")
	wantValue(t, &e, "")
	e.Update("app.clear", tea.PasteMsg{Content: "ctrl+c\n你好"})
	wantValue(t, &e, "ctrl+c\n你好")
	press(&e, "tui.editor.undo")
	wantValue(t, &e, "")
}
func TestDisabledShortcuts(t *testing.T) {
	t.Parallel()
	for _, key := range []tea.KeyPressMsg{{Code: 'h', Mod: tea.ModCtrl}, {Code: 'j', Mod: tea.ModCtrl}, {Code: 'd', Mod: tea.ModCtrl}, {Code: 'w', Mod: tea.ModCtrl}, {Code: 'd', Mod: tea.ModAlt}, {Code: tea.KeyEnter}, {Code: tea.KeyBackspace}} {
		e := editor()
		e.SetValue("safe")
		e.Update("", key)
		if e.Value() != "safe" {
			t.Fatalf("%+v => %q", key, e.Value())
		}
	}
}
func TestSemanticBindings(t *testing.T) {
	t.Parallel()
	e := editor()
	e.SetValue("one two")
	e.Update("tui.editor.deleteWordBackward", tea.KeyPressMsg{Code: 'q', Text: "q"})
	wantValue(t, &e, "one ")
	press(&e, "tui.editor.yank")
	wantValue(t, &e, "one two")
	press(&e, "tui.input.newLine")
	e.Update("", tea.KeyPressMsg{Text: "three"})
	wantValue(t, &e, "one two\nthree")
	press(&e, "tui.editor.cursorLineStart")
	if e.Area.Column() != 0 || e.Area.Line() != 1 {
		t.Fatal(e.Area.Column(), e.Area.Line())
	}
}
func TestUnicodeAndUndoPosition(t *testing.T) {
	t.Parallel()
	e := editor()
	e.SetValue("你é👨‍👩‍👧‍👦")
	press(&e, "tui.editor.deleteCharBackward")
	wantValue(t, &e, "你é")
	press(&e, "tui.editor.cursorLeft")
	if e.Area.Column() != 1 {
		t.Fatal(e.Area.Column())
	}
	press(&e, "tui.editor.deleteCharForward")
	wantValue(t, &e, "你")
	undo := e.state.undo
	press(&e, "tui.editor.undo")
	if text := undo[len(undo)-1].text; text != "" {
		t.Fatalf("popped undo retained %q", text)
	}
	if e.Value() != "你é" || e.Area.Column() != 1 {
		t.Fatal(e.Value(), e.Area.Column())
	}
}

func TestYankRepeatedPrefix(t *testing.T) {
	t.Parallel()
	e := editor()
	const text = "甲乙甲乙甲"
	e.SetValue(text)
	e.Area.SetCursorColumn(2)
	press(&e, "tui.editor.deleteToLineStart")
	require.That(t, e.Value() == "甲乙甲", "wrong prefix removed")
	press(&e, "tui.editor.yank")
	require.Thatf(t, e.Value() == text, "yank restored %q, want %q", e.Value(), text)
}

func TestKillYankPop(t *testing.T) {
	t.Parallel()
	e := editor()
	e.SetValue("one")
	press(&e, "tui.editor.deleteToLineStart")
	e.Update("", tea.KeyPressMsg{Text: "two"})
	press(&e, "tui.editor.deleteToLineStart")
	press(&e, "tui.editor.yank")
	wantValue(t, &e, "two")
	press(&e, "tui.editor.yankPop")
	wantValue(t, &e, "one")
	press(&e, "tui.editor.yankPop")
	wantValue(t, &e, "two")
}
func TestJumpAndExternalReplacement(t *testing.T) {
	t.Parallel()
	e := editor()
	e.SetValue("a b a")
	press(&e, "tui.editor.cursorLineStart")
	press(&e, "tui.editor.jumpForward")
	require.That(t, e.state.jump != 0, "not waiting")
	e.Update("", tea.KeyPressMsg{Code: 'a', Text: "a"})
	if e.Area.Column() != 4 || e.state.jump != 0 {
		t.Fatal(e.Area.Column())
	}
	press(&e, "tui.editor.jumpBackward")
	e.Update("", tea.KeyPressMsg{Code: tea.KeyEscape})
	require.That(t, e.state.jump == 0, "not cancelled")
	e.Update("", tea.KeyPressMsg{Text: "x"})
	e.SetValue("external")
	press(&e, "tui.editor.undo")
	wantValue(t, &e, "external")
}
func TestLogicalLineRestore(t *testing.T) {
	t.Parallel()
	e := editor()
	e.Area.SetWidth(8)
	const text = "long long long\n你好\nlast"
	for _, want := range []editorSnapshot{{text, 2, 4}, {text, 1, 2}, {text, 0, 10}} {
		e.SetValue(text)
		e.restoreEditor(want)
		press(&e, "tui.editor.deleteCharBackward")
		press(&e, "tui.editor.undo")
		require.Thatf(t, e.snapshot() == want, "restored %+v, want %+v", e.snapshot(), want)
	}
}

func TestCompletionPreservesUnicodeSuffixCursorAndUndo(t *testing.T) {
	t.Parallel()
	e := New()
	e.Area.Focus()
	e.SetValue("前文 @文 后文")
	e.Resize(20, 3)
	e.CompleteRange(3, 5, "@\"文件 名.go\"", 11)
	if e.Value() != "前文 @\"文件 名.go\" 后文" {
		t.Fatal(e.Value())
	}
	if e.CursorOffset() != 13 {
		t.Fatalf("wrong rune cursor: %d", e.CursorOffset())
	}
	e.Update("tui.editor.undo", tea.KeyPressMsg{})
	require.That(t, e.Value() == "前文 @文 后文", "completion not undoable")
}
