package input

import (
	"strings"
	"unicode"
	"unicode/utf8"

	rw "github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"
)

// Scroll positions the caret at the end of the last visible visual row without
// changing the draft or its undo history.
func (m *Editor) Scroll(delta int) {
	if delta == 0 {
		return
	}
	total := m.visualLineCount()
	m.scrollBrowsing = true
	offset := min(max(0, m.Area.ScrollYOffset()+delta), max(0, total-m.Area.Height()))
	target := min(total-1, offset+m.Area.Height()-1)
	// Start at the top so revealing the target puts it at the bottom,
	// even when scrolling up by less than a page.
	m.Area.MoveToBegin()
	m.seekVisualRow(target)
	// Anchor the viewport before snapping: Bubbles can wrap inside a cluster.
	m.syncViewport()
	line := m.Area.LineInfo()
	if line.RowOffset == line.Height-1 {
		m.Area.CursorEnd()
		return
	}
	// The wrap boundary belongs to the next row. Bubbles also trims the
	// trailing space of an overfull row before indexing it with the caret.
	text := lineAt(m.Value(), m.Area.Line())
	end := line.StartColumn + line.Width - 1
	m.Area.SetCursorColumn(end)
	if end > line.StartColumn && m.Area.LineInfo().CharOffset >= m.Area.Width() {
		r, _ := utf8.DecodeRuneInString(text[byteIndex(text, end):])
		if unicode.IsSpace(r) {
			end--
		}
	}
	start, _ := graphemeAt(text, end)
	m.Area.SetCursorColumn(start)
}

// BeginSelection is the textarea's direct visual-row seek. Clear it before
// updating so the next key can never replace text at the temporary anchor.
func (m *Editor) seekVisualRow(row int) {
	m.Area.BeginSelection(0, row-m.Area.ScrollYOffset())
	m.Area.ClearSelection()
}

func (m *Editor) View() string {
	return m.Area.View()
}

func (m *Editor) visualLineCount() int {
	// A single logical line can reuse the textarea's cached layout directly.
	if m.Area.LineCount() == 1 {
		m.wraps = nil
		return m.Area.LineInfo().Height
	}
	return m.wrappedRows(m.Value(), m.Area.LineCount())
}

type lineWrap struct {
	text        string
	width, rows int
}

// The scrollbar and cross-line cursor seeks need the same visual row counts.
// Retain at most one measurement per logical line, not past draft versions.
func (m *Editor) wrappedRows(text string, count int) int {
	if len(m.wraps) != m.Area.LineCount() {
		m.wraps = make([]lineWrap, m.Area.LineCount())
	}
	width, total := m.Area.Width(), 0
	for i := range min(count, len(m.wraps)) {
		line, rest, _ := strings.Cut(text, "\n")
		text = rest
		w := &m.wraps[i]
		if w.rows == 0 || w.width != width || w.text != line {
			*w = lineWrap{strings.Clone(line), width, wrappedLineCount(line, width)}
		}
		total += w.rows
	}
	return total
}

// wrappedLineCount mirrors Bubbles textarea's word wrapping, including its
// trailing caret row at exact-width boundaries. Keep only the current row and
// pending word: counting geometry must not create an editor or render its
// entire off-screen contents. Width is the textarea's actual content width,
// which already excludes the prompt, line-number gutter and frame padding.
func wrappedLineCount(text string, width int) int {
	width = max(1, width)
	// Bubbles turns every whitespace rune into one ordinary space. Keep
	// byte offsets into this normalized line and advance grapheme widths
	// in one pass so CJK/Unicode wrapping stays linear.
	if strings.IndexFunc(text, func(r rune) bool { return r != ' ' && unicode.IsSpace(r) }) >= 0 {
		text = strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return ' '
			}
			return r
		}, text)
	}
	rows, row, word, pending, rowW := 1, 0, 0, 0, 0
	advance := func(r rune, end, nextPending int) bool {
		if r == ' ' {
			if rowW < 0 {
				rowW = uniseg.StringWidth(text[row:word])
			}
			if rowW+pending+1 > width {
				rows++
				row, rowW = word, pending+1
			} else {
				rowW += pending + 1
			}
			word, pending = end, 0
			return true
		}
		pending = nextPending
		if pending+rw.RuneWidth(r) > width {
			if row != word {
				rows++
			}
			row, word, pending, rowW = word, end, 0, -1
			return true
		}
		return false
	}
	for base, g := 0, uniseg.NewGraphemes(text); g.Next(); {
		cStart, cEnd := g.Positions()
		cStart, cEnd = cStart+base, cEnd+base
		cluster, cWidth := text[cStart:cEnd], g.Width()
		if r, size := utf8.DecodeRuneInString(cluster); size == len(cluster) {
			advance(r, cEnd, pending+cWidth)
			continue
		}
		// Multi-rune cluster: step rune-by-rune so mid-cluster breaks match Bubbles.
		pendingBefore := pending
		for rel, cr := range cluster {
			end := cStart + rel + utf8.RuneLen(cr)
			next := pendingBefore + cWidth
			if end != cEnd {
				next = pendingBefore + uniseg.StringWidth(text[cStart:end])
			}
			if advance(cr, end, next) {
				base, g = word, uniseg.NewGraphemes(text[word:])
				break
			}
		}
	}
	if rowW < 0 {
		rowW = uniseg.StringWidth(text[row:word])
	}
	if rowW+pending >= width {
		rows++
	}
	return rows
}

func (m *Editor) ScrollPosition() (offset, total int, browsing bool) {
	return m.Area.ScrollYOffset(), m.visualLineCount(), m.scrollBrowsing
}
