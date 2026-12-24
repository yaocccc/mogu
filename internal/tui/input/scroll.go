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
	// Fast path: single-pass printable ASCII and ASCII whitespace with zero allocations.
	rows, rowW, pending, hasWord := 1, 0, 0, false
	ascii := true
	for i := 0; i < len(text); i++ {
		b := text[i]
		if b == ' ' || b == '\t' || b == '\n' || b == '\v' || b == '\f' || b == '\r' {
			if rowW+pending+1 > width {
				rows++
				rowW = pending + 1
			} else {
				rowW += pending + 1
			}
			pending, hasWord = 0, true
			continue
		}
		if b < ' ' || b > '~' {
			ascii = false
			break
		}
		pending++
		if pending+1 > width {
			if hasWord {
				rows++
			}
			rowW, pending, hasWord = pending, 0, true
		}
	}
	if ascii {
		if rowW+pending >= width {
			rows++
		}
		return rows
	}
	return wrappedLineCountUnicode(text, width)
}

func normalizeSpaces(text string) string {
	needMap := false
	for _, r := range text {
		if r != ' ' && unicode.IsSpace(r) {
			needMap = true
			break
		}
	}
	if !needMap {
		return text
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, text)
}

func wrappedLineCountUnicode(text string, width int) int {
	// Bubbles turns every whitespace rune into one ordinary space. Keep
	// byte offsets into this normalized line and advance grapheme widths
	// incrementally so CJK/Unicode wrapping stays linear.
	text = normalizeSpaces(text)
	rows, row, word, pending := 1, 0, 0, 0
	rowW, rowWValid := 0, true
	g := uniseg.NewGraphemes(text)
	base := 0
	for g.Next() {
		cStart, cEnd := g.Positions()
		cStart += base
		cEnd += base
		cluster := text[cStart:cEnd]
		cWidth := g.Width()
		r, size := utf8.DecodeRuneInString(cluster)
		if size == len(cluster) {
			if r == ' ' {
				if !rowWValid {
					rowW, rowWValid = uniseg.StringWidth(text[row:word]), true
				}
				if rowW+pending+1 > width {
					rows++
					row = word
					rowW = pending + 1
				} else {
					rowW += pending + 1
				}
				word, pending = cEnd, 0
				continue
			}
			pending += cWidth
			if pending+rw.RuneWidth(r) > width {
				if row != word {
					rows++
				}
				row, word, pending = word, cEnd, 0
				rowWValid = false
			}
			continue
		}
		// Multi-rune cluster (combining marks, ZWJ sequences, flags, etc.):
		// step rune-by-rune so mid-cluster breaks match Bubbles exactly.
		pendingBefore := pending
		for rel, cr := range cluster {
			pos := cStart + rel
			end := pos + utf8.RuneLen(cr)
			if cr == ' ' {
				if !rowWValid {
					rowW, rowWValid = uniseg.StringWidth(text[row:word]), true
				}
				if rowW+pending+1 > width {
					rows++
					row = word
				}
				word, pending = end, 0
				rowWValid = false
				base = word
				g = uniseg.NewGraphemes(text[word:])
				break
			}
			if end == cEnd {
				pending = pendingBefore + cWidth
			} else {
				pending = pendingBefore + uniseg.StringWidth(text[cStart:end])
			}
			if pending+rw.RuneWidth(cr) > width {
				if row != word {
					rows++
				}
				row, word, pending = word, end, 0
				rowWValid = false
				base = word
				g = uniseg.NewGraphemes(text[word:])
				break
			}
		}
	}
	if !rowWValid {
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
