package input

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	rw "github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"
)

const (
	piUndoLimit = 128
	piUndoBytes = 4 << 20
	piKillLimit = 32
	piKillBytes = 1 << 20
)

type piEditorSnapshot struct {
	text     string
	row, col int
}

// piEditorState belongs to this local editor, not to the RPC agent. All mutation is
// synchronous in Update. External draft replacement starts a fresh undo group.
type piEditorState struct {
	undo         []piEditorSnapshot
	kills        []string // newest first
	last         piEditorSnapshot
	seen, typing bool
	lastKill     bool
	jump         int
	yankBase     piEditorSnapshot
	yankIndex    int
	yankValid    bool
	// Sticky display column of a vertical-move chain, valid while the caret
	// and draft still equal verticalAt.
	vertical       bool
	verticalReset  bool // the editor, not Bubbles, now holds the target
	verticalTarget int
	verticalAt     piEditorSnapshot
}

func (m *Editor) snapshot() piEditorSnapshot {
	row, col := m.Area.Line(), m.Area.Column()
	return piEditorSnapshot{m.Area.Value(), row, col}
}

// Only explicitly mapped keys may use Bubbles' default bindings.
func (m *Editor) defaultKey(key tea.KeyPressMsg) tea.Cmd {
	keys := m.Area.KeyMap
	m.Area.KeyMap = textarea.DefaultKeyMap()
	var cmd tea.Cmd
	m.Area, cmd = m.Area.Update(key)
	m.Area.KeyMap = keys
	return cmd
}

func (m *Editor) piRestoreEditor(s piEditorSnapshot) {
	m.Area.SetValue(s.text)
	m.defaultKey(tea.KeyPressMsg{Code: tea.KeyHome, Mod: tea.ModCtrl})
	// CursorDown operates on visual rows. Starting at each logical line's
	// end skips its soft wraps, so this loop advances exactly one logical row.
	for m.Area.Line() < s.row && m.Area.Line() < m.Area.LineCount()-1 {
		m.Area.CursorEnd()
		m.Area.CursorDown()
	}
	m.Area.SetCursorColumn(s.col)
}

func (s *piEditorState) pushUndo(snapshot piEditorSnapshot) {
	if len(snapshot.text) > piUndoBytes {
		// Never jump across an edit whose pre-image could not be retained.
		s.undo = nil
		return
	}
	s.undo = append(s.undo, snapshot)
	left := piUndoBytes
	for i, entry := range slices.Backward(s.undo) {
		left -= len(entry.text)
		if left < 0 || len(s.undo)-i > piUndoLimit {
			s.undo = slices.Clone(s.undo[i+1:])
			break
		}
	}
}

func (s *piEditorState) kill(text string, backward bool) {
	if text == "" {
		return
	}
	if s.lastKill && len(s.kills) > 0 {
		if backward {
			text += s.kills[0]
		} else {
			text = s.kills[0] + text
		}
		s.kills = s.kills[1:]
	}
	if len(text) > piKillBytes {
		s.lastKill = false
		return
	}
	s.kills = append([]string{text}, s.kills...)
	total, n := 0, 0
	for n < len(s.kills) && n < piKillLimit && total+len(s.kills[n]) <= piKillBytes {
		total += len(s.kills[n])
		n++
	}
	s.kills = append([]string(nil), s.kills[:n]...)
	s.lastKill = true
}

func piRemovedText(before, after string) string {
	a, b := []rune(before), []rune(after)
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	j, k := len(a), len(b)
	for j > i && k > i && a[j-1] == b[k-1] {
		j--
		k--
	}
	return string(a[i:j])
}

// byteIndex converts a rune column to a clamped UTF-8 string offset.
func byteIndex(text string, column int) int {
	for i := range text {
		if column <= 0 {
			return i
		}
		column--
	}
	return len(text)
}

func lineStart(text string, row int) int {
	start := 0
	for range row {
		next := strings.IndexByte(text[start:], '\n')
		if next < 0 {
			return len(text)
		}
		start += next + 1
	}
	return start
}

func piEditorOffset(s piEditorSnapshot) int {
	return utf8.RuneCountInString(s.text[:lineStart(s.text, s.row)]) + s.col
}

func piSnapshotAt(text string, offset int) piEditorSnapshot {
	prefix := text[:byteIndex(text, offset)]
	row := strings.Count(prefix, "\n")
	col := utf8.RuneCountInString(prefix[strings.LastIndexByte(prefix, '\n')+1:])
	return piEditorSnapshot{text, row, col}
}

func piLineAt(text string, row int) string {
	head, _, _ := strings.Cut(text[lineStart(text, row):], "\n")
	return head
}

// piSnapCursor moves a caret inside a grapheme cluster to the cluster end.
// Bubbles positions vertical motion by rune, so it can stop between a base and
// its combining marks or ZWJ parts. The end matches where the terminal shows
// the caret and Bubbles' existing rounding for wide characters.
func (m *Editor) piSnapCursor() {
	m.piSnapCursorIn(m.Area.Value())
}

// piSnapCursorIn takes the current draft text to avoid rebuilding it per key.
func (m *Editor) piSnapCursorIn(text string) {
	col := m.Area.Column()
	if col <= 0 {
		return
	}
	line := piLineAt(text, m.Area.Line())
	caret := byteIndex(line, col)
	if caret >= len(line) {
		return // line end is always a boundary; keeps typing at the end cheap
	}
	// Two adjacent ASCII bytes always have a cluster break between them and no
	// carried segmentation state, so the scan can restart there.
	start := caret
	for start > 0 && !(line[start-1] < utf8.RuneSelf && line[start] < utf8.RuneSelf) {
		start--
	}
	g := uniseg.NewGraphemes(line[start:])
	end := start
	for end < caret && g.Next() {
		end += len(g.Str())
	}
	if end > caret {
		m.Area.SetCursorColumn(col + utf8.RuneCountInString(line[caret:end]))
	}
}

// piVerticalMove lets Bubbles move the caret, then snaps it out of a cluster.
// Snapping has to call SetCursorColumn, which clears Bubbles' private sticky
// column, so the editor keeps the chain's target and resumes Bubbles' column
// walk itself only after such a reset.
func (m *Editor) piVerticalMove(down bool, before piEditorSnapshot) tea.Cmd {
	s := &m.state
	chained := s.vertical && before == s.verticalAt
	target := m.Area.LineInfo().CharOffset
	resume := chained && s.verticalReset && s.verticalTarget > target
	if chained {
		target = max(target, s.verticalTarget)
	}
	key := tea.KeyPressMsg{Code: tea.KeyUp}
	if down {
		key.Code = tea.KeyDown
	}
	cmd := m.defaultKey(key)
	reset := false
	// ColumnOffset 0 means Bubbles' walk did not start or already hit the row
	// limit (LineInfo then reports the following row), so there is nothing to
	// resume.
	if nli := m.Area.LineInfo(); resume && nli.ColumnOffset > 0 {
		line := []rune(piLineAt(m.Area.Value(), m.Area.Line()))
		col, offset := m.Area.Column(), 0
		for _, r := range line[nli.StartColumn:col] {
			offset += rw.RuneWidth(r)
		}
		// Same loop and limits as Bubbles' setCursorLineRelative.
		for offset < target && col < len(line) && offset < nli.CharWidth-1 {
			offset += rw.RuneWidth(line[col])
			col++
		}
		if col != m.Area.Column() {
			m.Area.SetCursorColumn(col)
			reset = true
		}
	}
	col := m.Area.Column()
	m.piSnapCursor()
	reset = reset || m.Area.Column() != col
	s.vertical, s.verticalTarget, s.verticalAt = true, target, m.snapshot()
	s.verticalReset = reset || resume
	return cmd
}

// The keyboard and mouse both select whole clusters, including combining
// accents and joined emoji. A position past the last rune is an empty range.
func graphemeAt(text string, i int) (int, int) {
	g := uniseg.NewGraphemes(text)
	end := 0
	for g.Next() {
		start := end
		end += utf8.RuneCountInString(g.Str())
		if i < end {
			return start, end
		}
	}
	return end, end
}

func piCharBoundary(text string, pos int, backward bool) int {
	if backward {
		start, _ := graphemeAt(text, pos-1)
		return start
	}
	_, end := graphemeAt(text, pos)
	return end
}

// Movement and deletion use the same destination. Deletion always leaves
// the caret at the lower of the two offsets.
func (m *Editor) moveOrDelete(text string, pos, target int, remove bool) {
	if remove {
		lo, hi := min(pos, target), max(pos, target)
		text = text[:byteIndex(text, lo)] + text[byteIndex(text, hi):]
		target = lo
	}
	m.piRestoreEditor(piSnapshotAt(text, target))
}

// piWordParts follows pi-tui's word-navigation punctuation policy using UAX #29
// boundaries. Unlike Intl.Segmenter, uniseg has no ICU dictionary segmentation
// for languages such as Chinese/Thai; those word stops may differ, but complete
// grapheme clusters are always retained.
type piWordPart struct {
	text string
	kind int // 0 punctuation/symbols, 1 word-like, 2 whitespace
}

func piWordParts(text string) []piWordPart {
	const punctuation = "(){}[]<>.,;:'\"!?+-=*/\\|&%^$#@~`"
	var parts []piWordPart
	state := -1
	for text != "" {
		var word string
		word, text, state = uniseg.FirstWordInString(text, state)
		wordLike := strings.ContainsFunc(word, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) })
		kind := func(r rune) int {
			if unicode.IsSpace(r) || r == '\ufeff' {
				return 2
			}
			if wordLike && !strings.ContainsRune(punctuation, r) {
				return 1
			}
			return 0
		}
		// Most words need no subdivision. Only inspect grapheme boundaries
		// if their constituent runes have different editing behavior.
		first, _ := utf8.DecodeRuneInString(word)
		start, current := 0, kind(first)
		if strings.ContainsFunc(word, func(r rune) bool { return kind(r) != current }) {
			g := uniseg.NewGraphemes(word)
			for g.Next() {
				r, _ := utf8.DecodeRuneInString(g.Str())
				if k := kind(r); k != current {
					i, _ := g.Positions()
					parts = append(parts, piWordPart{word[start:i], current})
					start, current = i, k
				}
			}
		}
		parts = append(parts, piWordPart{word[start:], current})
	}
	return parts
}

func piWordBoundary(text string, pos int, backward bool) int {
	pos = max(0, min(pos, utf8.RuneCountInString(text)))
	cut := byteIndex(text, pos)
	fragment, step := text[cut:], 1
	if backward {
		fragment, step = text[:cut], -1
	}
	parts := piWordParts(fragment)
	if backward {
		slices.Reverse(parts)
	}
	// Skip leading spaces, then consume one word or a run of punctuation.
	punctuation := false
	for _, part := range parts {
		if punctuation && part.kind != 0 {
			break
		}
		pos += step * utf8.RuneCountInString(part.text)
		if part.kind == 1 {
			break
		}
		punctuation = part.kind == 0
	}
	return pos
}

// A new editing group cannot continue a kill, yank or pending character seek.
func (s *piEditorState) breakGroup() {
	s.typing, s.lastKill, s.yankValid, s.jump = false, false, false, 0
}

func (m *Editor) snapped() piEditorSnapshot {
	s := m.snapshot()
	m.piSnapCursorIn(s.text)
	s.col = m.Area.Column()
	return s
}

// piEdit accepts semantic actions; the caller owns bindings and history-edge
// navigation. Unbound control/Alt keys never reach Bubbles' legacy key map.
func (m *Editor) Update(action string, msg tea.Msg) tea.Cmd {
	m.scrollBrowsing = false
	key, isKey := msg.(tea.KeyPressMsg)
	unmodified := key.Mod&(tea.ModCtrl|tea.ModAlt|tea.ModSuper|tea.ModMeta|tea.ModHyper) == 0
	if isKey && unmodified && key.Text == "" && key.Code >= 32 && key.Code <= utf8.MaxRune {
		key.Text = string(key.Code)
	}
	paste, isPaste := msg.(tea.PasteMsg)
	if !isKey && !isPaste {
		var cmd tea.Cmd
		m.Area, cmd = m.Area.Update(msg)
		return cmd
	}
	if isPaste {
		key = tea.KeyPressMsg{Text: paste.Content}
		action = "" // pasted content is text, never a keybinding
	}
	// A caret placed outside Update (Scroll, direct textarea calls) must not
	// let this edit split a cluster.
	before := m.snapped()
	s := &m.state
	if s.seen && before.text != s.last.text {
		s.undo = nil
		s.breakGroup()
	}
	if action != "tui.editor.cursorUp" && action != "tui.editor.cursorDown" || s.jump != 0 {
		s.vertical = false // any other key ends the sticky chain, as in Bubbles
	}
	contiguous := s.seen && before == s.last
	plain := isPaste || unmodified && key.Text != ""
	var cmd tea.Cmd
	defer func() {
		s.last = m.snapped() // character seeks move by rune
		if s.last.text != before.text {
			m.revision++
		}
		s.seen = true
	}()

	if isPaste {
		s.jump = 0
	}
	if direction := s.jump; direction != 0 {
		s.breakGroup()
		if !plain { // Escape and non-character keys cancel the pending seek.
			return nil
		}
		target, n := utf8.DecodeRuneInString(key.Text)
		line := []rune(piLineAt(before.text, before.row))
		for i := before.col + direction; i >= 0 && i < len(line); i += direction {
			if line[i] == target {
				m.Area.SetCursorColumn(i)
				break
			}
		}
		if n < len(key.Text) {
			return m.Update("", tea.KeyPressMsg{Text: key.Text[n:]})
		}
		return nil
	}
	if action == "tui.editor.jumpForward" || action == "tui.editor.jumpBackward" {
		s.breakGroup()
		s.jump = 1
		if action == "tui.editor.jumpBackward" {
			s.jump = -1
		}
		return nil
	}
	if action == "tui.editor.undo" {
		if n := len(s.undo); n > 0 {
			m.piRestoreEditor(s.undo[n-1])
			s.undo = s.undo[:n-1]
		}
		s.breakGroup()
		return nil
	}
	if action == "tui.editor.yank" || action == "tui.editor.yankPop" {
		s.typing, s.lastKill = false, false
		pop := action == "tui.editor.yankPop"
		if len(s.kills) == 0 || pop && (!s.yankValid || !contiguous || len(s.kills) < 2) {
			return nil
		}
		s.pushUndo(before)
		if pop {
			s.yankIndex = (s.yankIndex + 1) % len(s.kills)
			m.piRestoreEditor(s.yankBase)
		} else {
			s.yankBase, s.yankIndex = before, 0
		}
		m.Area.InsertString(s.kills[s.yankIndex])
		s.yankValid = true
		return nil
	}
	s.yankValid = false
	killLine := strings.HasPrefix(action, "tui.editor.deleteToLine")
	kill := killLine || strings.HasPrefix(action, "tui.editor.deleteWord")
	if !kill {
		s.lastKill = false
	}
	typing := action == "" && plain && !isPaste
	backward := strings.HasSuffix(action, "Backward") || strings.HasSuffix(action, "Start")
	switch {
	case kill || strings.HasPrefix(action, "tui.editor.cursorWord"):
		pos := piEditorOffset(before)
		length := utf8.RuneCountInString(piLineAt(before.text, before.row))
		boundary := backward && before.col == 0 || !backward && before.col == length
		var target int
		if kill && (killLine || boundary) {
			// A kill at the line boundary joins the adjacent line.
			if backward {
				target = max(0, pos-max(1, before.col))
			} else {
				target = min(utf8.RuneCountInString(before.text), pos+max(1, length-before.col))
			}
		} else {
			target = piWordBoundary(before.text, pos, strings.HasSuffix(action, "Left") || strings.HasSuffix(action, "Backward"))
		}
		m.moveOrDelete(before.text, pos, target, strings.Contains(action, "delete"))
	case action == "tui.editor.cursorLeft" || action == "tui.editor.cursorRight" || action == "tui.editor.deleteCharBackward" || action == "tui.editor.deleteCharForward":
		pos := piEditorOffset(before)
		target := piCharBoundary(before.text, pos, backward || action == "tui.editor.cursorLeft")
		if target != pos {
			m.moveOrDelete(before.text, pos, target, strings.Contains(action, "delete"))
		}
	case action == "tui.editor.cursorUp" || action == "tui.editor.cursorDown":
		cmd = m.piVerticalMove(action == "tui.editor.cursorDown", before)
	case action == "" && plain:
		m.Area.InsertString(key.Text)
	default:
		if key, ok := editorKeys[action]; ok {
			cmd = m.defaultKey(key)
		}
	}
	after := m.snapshot()
	if after.text != before.text {
		if !typing || !s.typing || !contiguous {
			s.pushUndo(before)
		}
		if kill {
			s.kill(piRemovedText(before.text, after.text), backward)
		}
	}
	s.typing = typing
	return cmd
}

var editorKeys = map[string]tea.KeyPressMsg{
	"tui.editor.cursorLineStart": {Code: tea.KeyHome},
	"tui.editor.cursorLineEnd":   {Code: tea.KeyEnd},
	"tui.input.newLine":          {Code: tea.KeyEnter},
}

type Editor struct {
	Area           textarea.Model
	state          piEditorState
	revision       uint64
	scrollBrowsing bool
}

func New() Editor {
	a := textarea.New()
	// Report the real caret through tea.View so terminal IMEs can anchor to it.
	a.SetVirtualCursor(false)
	a.KeyMap = textarea.KeyMap{}
	a.CharLimit = 0
	// MaxHeight also caps logical content in Bubbles unless explicitly disabled.
	// UI callers still limit the visible viewport with SetHeight.
	a.MaxHeight = 0
	a.ShowLineNumbers = false
	a.Prompt = ""
	return Editor{Area: a}
}

// Resize uses the textarea's own word/grapheme wrapping and viewport clamping.
// MaxHeight is enabled only during this layout pass: leaving it set in fixed-
// height mode would also cap editable content in Bubbles' legacy behavior.
func (m *Editor) Resize(width, heightLimit int) {
	m.scrollBrowsing = false
	dynamic, maximum := m.Area.DynamicHeight, m.Area.MaxHeight
	m.Area.DynamicHeight = true
	m.Area.MaxHeight = max(1, heightLimit)
	m.Area.SetWidth(max(1, width)) // recalculates visual height and clamps stale offsets
	// InsertString/SetValue can leave the viewport's content stale until Update.
	// A non-key update synchronizes it without invoking any editor binding.
	focused := m.Area.Focused()
	if !focused {
		m.Area.Focus()
	}
	m.Area, _ = m.Area.Update(nil)
	if !focused {
		m.Area.Blur()
	}
	m.Area.DynamicHeight, m.Area.MaxHeight = dynamic, maximum
}

func (m *Editor) Value() string { return m.Area.Value() }

// Revision changes on edits and explicit resets, even when undo or deletion
// eventually leaves the same text. Moving the cursor alone is not an edit.
func (m *Editor) Revision() uint64 { return m.revision }

// ReplaceDraft records an external edit as one undoable operation.
func (m *Editor) ReplaceDraft(v string) {
	before := m.snapshot()
	s := &m.state
	if s.seen && s.last.text != before.text {
		s.undo = nil
	}
	s.pushUndo(before)
	undo := s.undo
	m.SetValue(v)
	m.state.undo, m.state.seen, m.state.last = undo, true, m.snapshot()
}

func (m *Editor) SetValue(v string) {
	m.revision++
	m.scrollBrowsing = false
	m.Area.SetValue(v)
	m.state = piEditorState{kills: m.state.kills}
}
func (m *Editor) Jumping() bool { return m.state.jump != 0 }
