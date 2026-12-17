package render

import (
	"bytes"
	"slices"

	"github.com/yuin/goldmark/ast"
)

// Keep one checkpoint in the live assistant's first prose section. Goldmark
// still parses the entire message; only Glamour and wrapping skip old blocks.
// Rows are raw (before link extraction or compaction), and never edited.
type markdownPrefix struct {
	source []byte // through the unchanged paragraph at the join
	start  int
	rows   []string // up to, but not including, that paragraph

	compacted []string
	cells     int
}

func (r *markdownRenderer) renderProse(source []byte, section ast.Node, first bool) ([]string, error) {
	p := r.prefix
	if p == nil || !first {
		return r.proseRows(source, section)
	}
	// A later reference definition can change even the first rendered line.
	// Skip HTML too, and don't pay for a second render on short messages.
	if len(source) < 512 || bytes.ContainsAny(source, "[<") {
		*p = markdownPrefix{}
		return r.proseRows(source, section)
	}

	// Only cross top-level prose and headings. A flush-left paragraph
	// surrounded by blank lines is an independent wrapping boundary. Check
	// it again in the new tree (e.g. a definition list can absorb a term).
	var join, next ast.Node
	var start, end int
	for n := section.FirstChild(); n != nil; n = n.NextSibling() {
		if n.Kind() == ast.KindHeading {
			continue
		}
		if n.Kind() != ast.KindParagraph || n.Lines().Len() == 0 {
			break
		}
		i := n.Lines().At(0).Start
		j := n.Lines().At(n.Lines().Len() - 1).Stop
		if !bytes.HasSuffix(source[:i], []byte("\n\n")) || !bytes.HasPrefix(source[j:], []byte("\n\n")) {
			continue
		}
		if i == p.start && j+2 == len(p.source) {
			join = n
		}
		next, start, end = n, i, j+2
	}
	if join == nil || !bytes.HasPrefix(source, p.source) {
		*p = markdownPrefix{}
	} else {
		dropBefore(section, join)
	}
	rows, err := r.proseRows(source, section)
	if err != nil {
		return nil, err
	}
	if len(p.rows) > 0 {
		rows = slices.Concat(p.rows, rows)
	}

	// Glamour prepends a newline to non-first paragraphs. Keep its exact
	// padding and ANSI bytes by matching the standalone suffix, including
	// the unchanged paragraph, rather than guessing the number of gap rows.
	// Only probe a short suffix, and amortize probes across several deltas.
	if start >= p.start+256 && len(source)-start <= 1024 {
		dropBefore(section, next)
		suffix, err := r.proseRows(source, section)
		cut := len(rows) - len(suffix)
		if err == nil && cut > len(p.rows) && len(suffix) > 0 && slices.Equal(rows[cut:], suffix) {
			p.source, p.start, p.rows = source[:end], start, rows[:cut:cut]
		}
	}
	return rows, nil
}

// Link extraction can remove OSC sequences. Only reuse measurements when
// the rows going into compaction still match the raw prefix exactly.
func (p *markdownPrefix) compact(rows []string) int {
	n := len(p.rows)
	if n == 0 || n > len(rows) || !slices.Equal(rows[:n], p.rows) {
		return compactRows(rows)
	}
	prev := copy(rows[:n], p.compacted)
	p.cells = max(p.cells, compactRows(rows[prev:n]))
	p.compacted = rows[:n:n]
	return max(p.cells, compactRows(rows[n:]))
}

func dropBefore(section, n ast.Node) {
	for section.FirstChild() != n {
		section.RemoveChild(section, section.FirstChild())
	}
}
