package input

import (
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// Point is the grapheme under one cell of the visible text area, as a
// half-open rune range [Lo, Hi) of logical line Row. A cell past the text of
// its visual row is the empty range at that row's end.
//
// Mouse selection never touches the textarea's own selection: Bubbles moves
// the caret with it and lets typing replace it, while a selection here is
// copy-only and leaves the caret and draft untouched.
type Point struct{ Row, Lo, Hi int }

func (p Point) before(q Point) bool { return p.Row < q.Row || (p.Row == q.Row && p.Lo < q.Lo) }
func (p Point) after(q Point) bool  { return p.Row > q.Row || (p.Row == q.Row && p.Hi > q.Hi) }

// rowBounds is the rune range [start, end) of logical row row that visual
// row y of the visible area shows, using the textarea's own wrapping and
// viewport offset. A row below the text resolves to the end of the draft and
// is empty.
func (m *Editor) rowBounds(y int) (row, start, end int, line string) {
	s := m.Area.PositionAt(0, y)
	line = piLineAt(m.Value(), s.Row)
	end = utf8.RuneCountInString(line)
	if n := m.Area.PositionAt(0, y+1); n.Row == s.Row && n.Col > s.Col {
		end = n.Col // a soft wrap: the next visual row continues this line
	}
	return s.Row, min(s.Col, end), end, line
}

// PointAt maps cell (x, y) of the visible text area, relative to its top-left
// cell, to the grapheme there. Coordinates are clamped to the area.
func (m *Editor) PointAt(x, y int) Point {
	x = max(0, x)
	y = min(max(0, y), max(0, m.Area.Height()-1))
	row, start, end, line := m.rowBounds(y)
	// PositionAt sums individual rune widths, overcounting joined emoji.
	g := uniseg.NewGraphemes(line[byteIndex(line, start):byteIndex(line, end)])
	col := start
	for g.Next() {
		x -= g.Width()
		if x < 0 {
			lo, hi := graphemeAt(line, col)
			return Point{row, lo, hi}
		}
		col += utf8.RuneCountInString(g.Str())
	}
	return Point{row, end, end}
}

// order returns the selection's start and end covering both points.
func order(a, b Point) (start, end Point) {
	start, end = a, b
	if b.before(a) {
		start = b
	}
	if a.after(b) {
		end = a
	}
	return start, end
}

// SelectedText is the draft text between two points, both included, with
// hard line breaks kept and soft wraps joined. It is "" for an empty draft.
func (m *Editor) SelectedText(a, b Point) string {
	text := m.Value()
	offset := func(row, col int) int {
		start := lineStart(text, row)
		line, _, _ := strings.Cut(text[start:], "\n")
		return start + byteIndex(line, col)
	}
	first, last := order(a, b)
	lo, hi := offset(first.Row, first.Lo), offset(last.Row, last.Hi)
	return text[min(lo, hi):hi]
}

// SelectedCells is the cell range [lo, hi) of visible row y covered by the
// selection between a and b, measured like the textarea measures cells.
func (m *Editor) SelectedCells(y int, a, b Point) (lo, hi int, ok bool) {
	row, start, end, line := m.rowBounds(y)
	first, last := order(a, b)
	if row < first.Row || row > last.Row {
		return 0, 0, false
	}
	from, to := start, end
	if row == first.Row {
		from = max(from, first.Lo)
	}
	if row == last.Row {
		to = min(to, last.Hi)
	}
	if from >= to {
		return 0, 0, false
	}
	visible := line[byteIndex(line, start):byteIndex(line, to)]
	lo = uniseg.StringWidth(visible[:byteIndex(visible, from-start)])
	hi = uniseg.StringWidth(visible)
	return lo, hi, hi > lo
}
