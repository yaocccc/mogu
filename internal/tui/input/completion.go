package input

import "unicode/utf8"

// ValueAndCursor takes one editor snapshot for both the draft and rune offset.
func (m *Editor) ValueAndCursor() (string, int) {
	s := m.snapshot()
	return s.text, piEditorOffset(s)
}

// CursorOffset is a rune offset, independent of terminal cells and soft wraps.
func (m *Editor) CursorOffset() int { return piEditorOffset(m.snapshot()) }

// CompleteRange replaces a rune range as one undoable edit and keeps the cursor
// at cursor runes into the inserted text. It never interprets inserted key bytes.
func (m *Editor) CompleteRange(start, end int, text string, cursor int) {
	before := m.snapshot()
	start = max(0, min(start, utf8.RuneCountInString(before.text)))
	end = max(start, end)
	cursor = max(0, min(cursor, utf8.RuneCountInString(text)))
	next := before.text[:byteIndex(before.text, start)] + text + before.text[byteIndex(before.text, end):]
	if next != before.text {
		m.revision++
		m.state.pushUndo(before)
	}
	m.piRestoreEditor(piSnapshotAt(next, start+cursor))
	m.state.last = m.snapshot()
	m.state.seen = true
	m.state.breakGroup()
}
