package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
	"github.com/yaocccc/mogu/internal/tui/input"
	"github.com/yaocccc/mogu/internal/tui/render"
)

// Mouse selection is ported from pi-goui internal/core/ui/mouse.go and
// tool_inspector.go (MIT, Copyright (c) 2026 cavaldos): pressing the left
// button on text and dragging highlights it; releasing copies it with OSC 52
// (tea.SetClipboard) and shows "Copied". A press that does not move stays a
// click, so folds and task rows act on release. Selections copy only: the
// transcript, the tool inspector and Mogu's addition, the input box, are
// never changed by them. Shift is left to the terminal's own selection.
//
// There is one selection at a time. The transcript and inspector copy from
// the display snapshot taken when the drag began; the document is not
// rebuilt while the button is held, so streaming never moves the text under
// the pointer.

type selArea int

const (
	selNone selArea = iota
	selTranscript
	selPane
	selEditor
)

// textPoint is a document row and a display cell in it.
type textPoint struct{ line, cell int }

// paneKey identifies the inspector page a selection belongs to.
type paneKey struct {
	tab        int
	item, task string
	worker     *workerPage
	parent     *toolInspector
}

type mouseSelection struct {
	area            selArea
	tab             int
	w, h            int // terminal size at the press
	dragging, moved bool
	press           tea.Mouse // replayed as a click when the press never moved

	// Transcript and inspector: document points and the immutable rows.
	anchor, end textPoint
	doc         render.DocumentRows
	pane        paneKey

	// Input box: graphemes of the draft it was made on.
	from, to input.Point
	draft    string
}

func (s *mouseSelection) active() bool { return s.area != selNone }

func (s *mouseSelection) ordered() (textPoint, textPoint) {
	a, b := s.anchor, s.end
	if a.line > b.line || (a.line == b.line && a.cell > b.cell) {
		a, b = b, a
	}
	return a, b
}

// cellSpan snaps a cell outward to the whole grapheme under it, so a copy
// never holds half of a wide character.
func cellSpan(line string, cell int) (int, int) {
	at := 0
	g := uniseg.NewGraphemes(ansi.Strip(line))
	for g.Next() {
		width := ansi.StringWidth(g.Str())
		if cell < at+width {
			return at, at + width
		}
		at += width
	}
	return at, at
}

// bounds is the selected cell range of document row row (plain text line).
// Rows marked as frame or padding are never selected.
func (s *mouseSelection) bounds(line string, row int) (int, int, bool) {
	if !s.moved {
		return 0, 0, false
	}
	a, b := s.ordered()
	if row < a.line || row > b.line {
		return 0, 0, false
	}
	lo, hi := 0, ansi.StringWidth(line)
	if row == a.line {
		lo, _ = cellSpan(line, a.cell)
	}
	if row == b.line {
		_, hi = cellSpan(line, b.cell)
	}
	if span, ok := s.doc.Span(row); ok {
		if !span.Content {
			return 0, 0, false
		}
		lo, hi = max(lo, span.Start), min(hi, span.End)
	}
	return lo, hi, hi > lo
}

// docText is the selected text of the snapshot: screen padding at line ends
// is dropped, indentation and empty lines in between are kept.
func (s *mouseSelection) docText() string {
	if !s.moved {
		return ""
	}
	a, b := s.ordered()
	var selected []string
	for row := max(0, a.line); row <= b.line && row < s.doc.LineCount(); row++ {
		if span, ok := s.doc.Span(row); ok && !span.Content {
			continue
		}
		line := ansi.Strip(s.doc.Line(row))
		part := ""
		if lo, hi, ok := s.bounds(line, row); ok {
			part = ansi.Cut(line, lo, hi)
		}
		selected = append(selected, strings.TrimRight(part, " "))
	}
	return render.Clean(strings.Join(selected, "\n"))
}

// highlight shows cells [lo, hi) of a styled row in reverse video.
func (m *Model) highlight(row string, lo, hi int) string {
	mid := ansi.Strip(ansi.Cut(row, lo, hi))
	return ansi.Cut(row, 0, lo) + "\x1b[7m" + paint(mid, m.opts.Theme.Text) + "\x1b[27m" + ansi.Cut(row, hi, ansi.StringWidth(row))
}

// docHighlight highlights the visible document row row of the snapshot.
func (m *Model) docHighlight(area selArea, rows render.DocumentRows, row int, styled string) string {
	s := &m.sel
	if s.area != area || s.doc != rows || s.tab != m.cur.id {
		return styled
	}
	if lo, hi, ok := s.bounds(ansi.Strip(rows.Line(row)), row); ok {
		return m.highlight(styled, lo, hi)
	}
	return styled
}

// adoptRows keeps a finished selection across a rebuild that left its rows'
// text unchanged (pi-goui document.go); otherwise it is dropped.
func (m *Model) adoptRows(area selArea, rows render.DocumentRows) {
	s := &m.sel
	if s.area != area || s.doc == rows {
		return
	}
	a, b := s.ordered()
	old := s.doc
	same := s.moved && a.line >= 0 && b.line < old.LineCount() && b.line < rows.LineCount()
	for row := a.line; same && row <= b.line; row++ {
		before, had := old.Span(row)
		after, has := rows.Span(row)
		// Colors may change (a frame's gradient follows its height); the
		// copied text and its cells may not.
		same = had == has && before == after && ansi.Strip(old.Line(row)) == ansi.Strip(rows.Line(row))
	}
	if same {
		s.doc = rows
	} else {
		m.sel = mouseSelection{}
	}
}

// freezing reports whether area's document must not be rebuilt: the button
// is held on it.
func (m *Model) freezing(area selArea, tab int) bool {
	return m.sel.dragging && m.sel.area == area && m.sel.tab == tab
}

func (m *Model) currentPane() paneKey {
	p := &m.inspector
	return paneKey{p.tabID, p.itemID, p.task, p.worker, p.parent}
}

// beginSelection starts a gesture on the transcript, the inspector body or
// the input box. It reports false where text cannot be selected.
func (m *Model) beginSelection(v tea.Mouse, area selArea) bool {
	m.sel = mouseSelection{}
	t := m.cur
	if t == nil || m.height < 8 || v.Mod&tea.ModShift != 0 || !m.pointerInteractive() {
		return false
	}
	s := mouseSelection{area: area, tab: t.id, w: m.width, h: m.height, dragging: true, press: v}
	switch area {
	case selTranscript:
		l := m.lay
		mx := v.X - l.mainX
		if m.showDashboard(t) || !t.hasItems() || mx < 0 || mx >= l.mainW || v.Y < l.bodyTop || v.Y >= l.bodyTop+l.bodyHeight ||
			t.offset+v.Y-l.bodyTop >= t.doc.LineCount() {
			return false // blank rows below the last message are no target
		}
		s.doc = t.doc.DocumentRows
		s.anchor = m.transcriptPoint(t, v.X, v.Y)
	case selPane:
		left, width := m.inspectorBounds()
		inset := m.inspectorInset()
		rows := m.inspectorRows()
		top := m.inspectorBodyTop()
		if v.Y < top || v.Y >= top+m.inspectorBodyHeight() || v.X < left+inset || v.X >= left+width-inset ||
			m.inspector.offset+v.Y-top >= inspectorRowCount(rows) {
			return false
		}
		s.doc, s.pane = rows, m.currentPane()
		s.anchor = m.panePoint(v.X, v.Y, inspectorRowCount(rows))
	case selEditor:
		x, y, ok := m.editorCell(v.X, v.Y)
		if !ok || t.editor.Value() == "" {
			return false // an empty input shows only its placeholder
		}
		s.draft = t.editor.Value()
		s.from = t.editor.PointAt(x, y)
		s.to = s.from
	}
	s.end = s.anchor
	m.sel = s
	return true
}

func (m *Model) transcriptPoint(t *tab, x, y int) textPoint {
	l := m.lay
	row := t.offset + min(max(0, y-l.bodyTop), max(0, l.bodyHeight-1))
	row = min(max(0, row), max(0, t.doc.LineCount()-1))
	return textPoint{row, min(max(0, x-l.mainX), max(0, l.mainW-1))}
}

func (m *Model) panePoint(x, y, count int) textPoint {
	left, width := m.inspectorBounds()
	inset := m.inspectorInset()
	row := m.inspector.offset + min(max(0, y-m.inspectorBodyTop()), max(0, m.inspectorBodyHeight()-1))
	row = min(max(0, row), max(0, count-1))
	return textPoint{row, min(max(0, x-left-inset), max(0, width-2*inset-1))}
}

// editorCell maps a screen cell to the visible text area of the input box.
func (m *Model) editorCell(x, y int) (int, int, bool) {
	l := m.lay
	if l.editorTop <= 0 || l.editorRows <= 0 {
		return 0, 0, false
	}
	ex, ey := x-l.mainX-2, y-l.editorTop-1
	return ex, ey, ex >= 0 && ex < max(1, l.mainW-4) && ey >= 0 && ey < l.editorRows
}

// drag follows the held button, scrolling the transcript or inspector by a
// row while the pointer is past their edge.
func (m *Model) drag(v tea.Mouse) {
	s := &m.sel
	t := m.cur
	if !s.dragging || v.Button != tea.MouseLeft || t == nil || t.id != s.tab {
		return
	}
	switch s.area {
	case selTranscript:
		l := m.lay
		if v.Y >= l.bodyTop+l.bodyHeight {
			m.scroll(1)
		} else if v.Y <= l.bodyTop && s.end.line <= t.offset && t.offset > 0 {
			m.scroll(-1)
		}
		s.end = m.transcriptPoint(t, v.X, v.Y)
	case selPane:
		bottom := max(0, inspectorRowCount(s.doc)-m.inspectorBodyHeight())
		top := m.inspectorBodyTop()
		if v.Y < top {
			m.inspector.offset = max(0, m.inspector.offset-1)
		} else if v.Y >= top+m.inspectorBodyHeight() {
			m.inspector.offset = min(bottom, m.inspector.offset+1)
		}
		s.end = m.panePoint(v.X, v.Y, inspectorRowCount(s.doc))
	case selEditor:
		l := m.lay
		s.to = t.editor.PointAt(v.X-l.mainX-2, v.Y-l.editorTop-1)
		if s.to != s.from {
			s.moved = true
		}
		return
	}
	if s.end != s.anchor {
		s.moved = true
	}
	if s.moved {
		switch s.area {
		case selTranscript:
			t.follow = false
		case selPane:
			if w := m.inspector.worker; w != nil {
				w.follow = false
			}
		}
	}
}

// release ends the gesture: a selection is copied, an unmoved press acts as
// the click it was.
func (m *Model) release(v tea.Mouse) tea.Cmd {
	s := &m.sel
	if !s.dragging {
		return nil
	}
	if v.Button != tea.MouseLeft && v.Button != tea.MouseNone {
		return nil
	}
	v.Button = tea.MouseLeft // some terminals report a release without a button
	m.drag(v)
	s.dragging = false
	if !s.moved {
		press, area := s.press, s.area
		m.sel = mouseSelection{}
		switch area {
		case selTranscript:
			return m.transcriptTap(press.X, press.Y, true)
		case selPane:
			return m.paneTap(press.X, press.Y, true)
		}
		return nil
	}
	if text := m.selectionText(); text != "" {
		return m.copyText(text)
	}
	return nil
}

func (m *Model) selectionText() string {
	s := &m.sel
	switch s.area {
	case selTranscript, selPane:
		return s.docText()
	case selEditor:
		if t := m.cur; t != nil && t.id == s.tab && s.moved {
			return t.editor.SelectedText(s.from, s.to)
		}
	}
	return ""
}

func (m *Model) copyText(text string) tea.Cmd {
	m.notice(m.tr("Copied", "已复制"))
	return tea.SetClipboard(text)
}

// selectionKey copies the selection again on the copy keys, ahead of their
// other uses (Ctrl+C also clears the input and quits); any other key ends
// the selection. handled reports a copy.
func (m *Model) selectionKey(match func(string) bool) (tea.Cmd, bool) {
	if !m.sel.active() {
		return nil, false
	}
	if match("tui.input.copy") || match("app.message.copy") {
		if text := m.selectionText(); text != "" {
			return m.copyText(text), true
		}
	}
	m.sel = mouseSelection{}
	return nil, false
}

// syncSelection drops a selection whose surface went away or changed:
// another tab, a resize, an overlay, sidebar focus, an edited draft or
// another inspector page.
func (m *Model) syncSelection() {
	s := &m.sel
	if !s.active() {
		return
	}
	t := m.cur
	drop := t == nil || t.id != s.tab || m.width != s.w || m.height != s.h || m.height < 8 || !m.pointerInteractive()
	if !drop {
		switch s.area {
		case selTranscript:
			drop = m.showDashboard(t) || m.inspectorFullscreen()
		case selPane:
			drop = !m.inspectorOpen() || m.currentPane() != s.pane
		case selEditor:
			drop = t.editor.Value() != s.draft || m.inspectorFullscreen()
		}
	}
	if drop {
		m.sel = mouseSelection{}
	}
}

// editorHighlight marks the selected cells of the visible input rows.
func (m *Model) editorHighlight(t *tab, body []string) {
	s := &m.sel
	if s.area != selEditor || s.tab != t.id || !s.moved {
		return
	}
	for i := range body {
		if lo, hi, ok := t.editor.SelectedCells(i, s.from, s.to); ok {
			body[i] = m.highlight(body[i], lo, min(hi, ansi.StringWidth(body[i])))
		}
	}
}
