package input

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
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
func (m *Editor) rowBounds(y int, lines [][]rune) (row, start, end int) {
	s := m.Area.PositionAt(0, y)
	row, start, end = s.Row, s.Col, 0
	if row >= len(lines) {
		return row, start, start
	}
	end = len(lines[row])
	if n := m.Area.PositionAt(0, y+1); n.Row == row && n.Col > start {
		end = n.Col // a soft wrap: the next visual row continues this line
	}
	return row, min(start, end), end
}

func (m *Editor) lines() [][]rune {
	raw := strings.Split(m.Value(), "\n")
	out := make([][]rune, len(raw))
	for i, l := range raw {
		out[i] = []rune(l)
	}
	return out
}

// PointAt maps cell (x, y) of the visible text area, relative to its top-left
// cell, to the grapheme there. Coordinates are clamped to the area.
func (m *Editor) PointAt(x, y int) Point {
	lines := m.lines()
	y = min(max(0, y), max(0, m.Area.Height()-1))
	row, start, end := m.rowBounds(y, lines)
	if row >= len(lines) {
		return Point{Row: row}
	}
	col := m.Area.PositionAt(max(0, x), y).Col
	if col < start || col >= end {
		return Point{row, end, end}
	}
	lo, hi := graphemeAt(lines[row], col)
	return Point{row, lo, hi}
}

// graphemeAt is the rune range of the grapheme containing rune i.
func graphemeAt(line []rune, i int) (lo, hi int) {
	g := uniseg.NewGraphemes(string(line))
	at := 0
	for g.Next() {
		n := len(g.Runes())
		if i < at+n {
			return at, at + n
		}
		at += n
	}
	return len(line), len(line)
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
	if m.Value() == "" {
		return ""
	}
	lines := m.lines()
	start, end := order(a, b)
	if start.Row >= len(lines) || (start.Row == end.Row && start.Lo >= end.Hi) {
		return ""
	}
	end.Row = min(end.Row, len(lines)-1)
	var out strings.Builder
	for row := start.Row; row <= end.Row; row++ {
		line := lines[row]
		lo, hi := 0, len(line)
		if row == start.Row {
			lo = min(start.Lo, hi)
		}
		if row == end.Row {
			hi = min(end.Hi, hi)
		}
		if row > start.Row {
			out.WriteByte('\n')
		}
		if lo < hi {
			out.WriteString(string(line[lo:hi]))
		}
	}
	return out.String()
}

// SelectedCells is the cell range [lo, hi) of visible row y covered by the
// selection between a and b, measured like the textarea measures cells.
func (m *Editor) SelectedCells(y int, a, b Point) (lo, hi int, ok bool) {
	if m.Value() == "" {
		return 0, 0, false
	}
	lines := m.lines()
	row, start, end := m.rowBounds(y, lines)
	first, last := order(a, b)
	if row >= len(lines) || row < first.Row || row > last.Row {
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
	line := lines[row]
	for i := start; i < to; i++ {
		w := ansi.StringWidth(string(line[i]))
		if i < from {
			lo += w
		}
		hi += w
	}
	return lo, hi, hi > lo
}
