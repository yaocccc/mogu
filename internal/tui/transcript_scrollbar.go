package tui

import (
	"time"

	"github.com/yaocccc/mogu/internal/tui/render"
)

// The transcript scrollbar is ported from pi-goui
// internal/core/ui/transcript_scrollbar.go (MIT, Copyright (c) 2026
// cavaldos): while the conversation overflows and the user has just scrolled
// it (wheel, keys, [↓ Latest] or dragging a selection past the edge), the
// last column of the visible rows shows a track (│) and a thumb (┃) for a
// short while. It is drawn over the screen rows only, so it is never part of
// a copied selection, and it is not a click target. Streaming that follows
// the end does not show it.

// scrollbarShown is how long the bar stays after the last scroll.
const scrollbarShown = 800 * time.Millisecond

// noteScroll shows the bar for a while after a manual scroll.
func (t *tab) noteScroll() { t.scrollbarUntil = time.Now().Add(scrollbarShown) }

// scrollbarVisible reports whether t's bar is still shown at now.
func (t *tab) scrollbarVisible(now time.Time) bool { return now.Before(t.scrollbarUntil) }

// transcriptThumb places a thumb of at least one row; its position follows
// offset over the scrollable range. size is zero when nothing overflows.
func transcriptThumb(total, height, offset int) (start, size int) {
	if height <= 0 || total <= height {
		return 0, 0
	}
	size = max(1, height*height/total)
	start = min(max(0, offset), total-height) * (height - size) / (total - height)
	return start, size
}

// overlayScrollbar draws the bar over the last column of the visible
// transcript rows (main-pane coordinates, w cells wide).
func (m *Model) overlayScrollbar(t *tab, rows []string, w int, now time.Time) {
	if w < 2 || !t.scrollbarVisible(now) {
		return
	}
	start, size := transcriptThumb(t.transcriptLines(), len(rows), t.offset)
	if size == 0 {
		return
	}
	for i := range rows {
		mark := "│"
		if i >= start && i < start+size {
			mark = "┃"
		}
		// Overlay one terminal cell; a wide glyph split by the edge becomes
		// a space so nothing shifts.
		rows[i] = backdrop(rows[i], 0, w-1) + render.ScrollbarMark(mark)
	}
}
