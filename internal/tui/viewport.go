package tui

import "github.com/yaocccc/mogu/internal/tui/render"

// Viewport belongs to a tab, not to the terminal. Capture from the last
// published document, even when several updates arrived while off screen.
type Viewport struct {
	follow bool
	offset int
	anchor *readingAnchor
}

type readingAnchor struct {
	id, parent, next, previous string
	prose                      bool
	row, offset                int
}

func (v *Viewport) capture(doc render.Document) {
	if v.follow {
		return
	}
	blocks := doc.Blocks
	i := max(0, blockAtOrBefore(blocks, v.offset))
	for i < len(blocks) && (blocks[i].End <= v.offset || blocks[i].ID == "") {
		i++
	}
	if i == len(blocks) {
		return
	}
	b := blocks[i]
	a := &readingAnchor{id: b.ID, row: v.offset - b.Start, offset: v.offset}
	if b.Role == "assistant" && a.row >= b.ProseOffset {
		a.prose = true
		a.row -= b.ProseOffset
	}
	if i > 0 {
		a.previous = blocks[i-1].ID
	}
	if i+1 < len(blocks) {
		a.next = blocks[i+1].ID
	}
	// A folded call (or a clipped earlier call) falls back to its run.
	if render.IsTool(b.Role) || b.Role == "toolEarlier" || b.InspectorParent != "" {
		for j := i - 1; j >= 0; j-- {
			if blocks[j].Role == "toolGroup" {
				a.parent = blocks[j].ID
				break
			}
		}
	}
	v.anchor = a
}

func (v *Viewport) rename(from, to string) {
	if a := v.anchor; a != nil && from != "" {
		for _, id := range []*string{&a.id, &a.parent, &a.next, &a.previous} {
			if *id == from {
				*id = to
			}
		}
	}
}

func (a readingAnchor) locate(blocks []render.Block) int {
	// Try the same neighborhood first. Most streaming edits are below it.
	start := max(0, blockAtOrBefore(blocks, a.offset))
	fallback := a.offset
	best := 0
	for i := range blocks {
		b := blocks[(start+i)%len(blocks)]
		if b.ID == "" {
			continue
		}
		switch b.ID {
		case a.id:
			row := a.row
			if a.prose {
				row += b.ProseOffset
			}
			return min(b.Start+row, b.End-1)
		case a.parent:
			best, fallback = 3, b.Start
		case a.next:
			if best < 2 {
				best, fallback = 2, b.Start
			}
		case a.previous:
			if best < 1 {
				best, fallback = 1, b.End-1
			}
		}
	}
	return fallback
}

func (v *Viewport) position(doc render.Document, lines, height int) {
	if v.follow {
		v.offset = max(0, lines-height)
	} else {
		if v.anchor != nil {
			v.offset = v.anchor.locate(doc.Blocks)
		}
		// Keep blank space below a short window rather than moving a reader
		// down the screen on a prepend, a fold or a height-only resize.
		v.offset = max(0, min(v.offset, lines-1))
	}
	v.anchor = nil
}

func (v *Viewport) scrollBy(delta, lines, height int) {
	v.anchor = nil
	last := max(0, lines-height)
	if v.follow {
		v.offset = last
	}
	limit := last
	if delta < 0 {
		limit = max(v.offset, last)
	}
	v.offset = max(0, min(limit, v.offset+delta))
	v.follow = v.offset == last
}
