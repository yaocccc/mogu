package input

import (
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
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
	m.defaultKey(tea.KeyPressMsg{Code: tea.KeyHome, Mod: tea.ModCtrl})
	for range target {
		m.Area.CursorDown()
	}
	line := m.Area.LineInfo()
	end := line.StartColumn + line.Width
	if line.RowOffset < line.Height-1 {
		// A soft-wrap boundary belongs to the next row. Stay on this row.
		end = max(line.StartColumn, end-1)
	}
	m.Area.SetCursorColumn(end)
	m.Area, _ = m.Area.Update(nil)
}

func (m *Editor) View() string {
	return m.Area.View()
}

func (m *Editor) visualLineCount() int {
	// A single logical line can reuse the textarea's cached layout directly.
	if m.Area.LineCount() == 1 {
		return m.Area.LineInfo().Height
	}
	total := 0
	for line := range strings.SplitSeq(m.Value(), "\n") {
		total += wrappedLineCount(line, m.Area.Width())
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
	// byte offsets into this normalized line instead of rebuilding rune slices.
	measure := func(s string) int { return len(s) }
	text = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if r < ' ' || r > '~' {
			measure = uniseg.StringWidth
		}
		return r
	}, text)
	rows, row, word, pending := 1, 0, 0, 0
	for i, r := range text {
		if r == ' ' {
			if measure(text[row:word])+pending+1 > width {
				rows++
				row = word
			}
			word, pending = i+1, 0
			continue
		}
		end := i + utf8.RuneLen(r)
		pending = measure(text[word:end])
		if pending+rw.RuneWidth(r) > width {
			if row != word {
				rows++
			}
			row, word, pending = word, end, 0
		}
	}
	if measure(text[row:word])+pending >= width {
		rows++
	}
	return rows
}

func (m *Editor) ScrollPosition() (offset, total int, browsing bool) {
	return m.Area.ScrollYOffset(), m.visualLineCount(), m.scrollBrowsing
}
