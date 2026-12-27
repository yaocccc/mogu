package tui

import (
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
)

const inboxWide = 120 // content cells, excluding the sidebar

func inboxLane(kind string) int {
	switch kind {
	case "waiting":
		return 0
	case "error":
		return 1
	case "unread":
		return 2
	}
	return 3
}

// Each lane is a contiguous range of the filtered, ordered rows.
func (b *inboxPage) laneBounds() [5]int {
	var bounds [5]int
	for i := range 4 {
		end := bounds[i]
		for end < len(b.rows) && inboxLane(b.rows[end].Kind) == i {
			end++
		}
		bounds[i+1] = end
	}
	return bounds
}

func (m *Model) jumpInboxLane(step int) {
	b := &m.board
	if b.current() == nil {
		return
	}
	bounds := b.laneBounds()
	lane := inboxLane(b.current().Kind)
	for i := lane + step; i >= 0 && i < 4; i += step {
		if bounds[i] < bounds[i+1] {
			delta := bounds[i] - bounds[lane]
			if m.lay.mainW >= inboxWide {
				b.offset += delta // preserve the lane-relative scroll position
			}
			b.cursor = min(b.cursor+delta, bounds[i+1]-1)
			return
		}
	}
}

func (r inboxRow) cardHeight() int {
	if r.Summary != "" {
		return 3
	}
	return 2
}

// Walk back by whole cards. The first visible section always has a header;
// each further section costs one extra line in addition to the card gap.
func (b *inboxPage) pageStart(first, end, height int) int {
	i := end - 1
	height -= b.rows[i].cardHeight()
	for i > first {
		height -= b.rows[i-1].cardHeight() + 1
		if inboxLane(b.rows[i-1].Kind) != inboxLane(b.rows[i].Kind) {
			height--
		}
		if height < 0 {
			break
		}
		i--
	}
	return i
}

// Retain only the painted rectangles for the last frame, not the gaps.
type inboxCard struct {
	x, y, w, h int
	index      int
	key        inboxSelection
}

func (m *Model) inboxCards(rows []string, w int) {
	b, th := &m.board, m.opts.Theme
	bounds := b.laneBounds()
	wide := w >= inboxWide
	first, end := 0, len(b.rows)
	if wide {
		i := inboxLane(b.current().Kind)
		first, end = bounds[i], bounds[i+1]
	}
	bottom := len(rows)
	height := bottom - inboxListY
	// Keep the selected card in view, filling from above on the last page.
	b.offset = max(b.pageStart(first, b.cursor+1, height), min(b.offset, b.cursor, b.pageStart(first, end, height)))
	now := time.Now()
	y := inboxListY - 1
	for i, status := range []struct{ name, color string }{
		{m.tr("Waiting", "待处理"), th.Warning}, {m.tr("Error", "异常"), th.Error},
		{m.tr("Unread", "未读"), th.Success}, {m.tr("Working", "进行中"), th.Accent},
	} {
		start, stop := bounds[i], bounds[i+1]
		x, width, top := 0, w, max(start, b.offset)
		if wide {
			x = i * (w + 2) / 4
			width = (i+1)*(w+2)/4 - x - 2
			y = inboxListY - 1
			if start < stop {
				top = min(start+b.offset-first, b.pageStart(start, stop, height))
			}
		} else if top >= stop || y+1 >= bottom {
			continue
		}
		header := "  " + bold(status.name+" "+strconv.Itoa(stop-start), status.color)
		rule := strings.Repeat("─", max(0, width-ansi.StringWidth(header)-2))
		rows[y] = fit(rows[y], x) + header + paint("  "+rule, th.Muted)
		y++
		for j := top; j < stop && y < bottom; j++ {
			r := b.rows[j]
			card := inboxCard{x, y, width, min(r.cardHeight(), bottom-y), j, r.key()}
			m.lay.inbox = append(m.lay.inbox, card)
			m.drawInboxCard(rows, card, r, now)
			y += card.h + 1
		}
	}
}

func (m *Model) drawInboxCard(rows []string, c inboxCard, r inboxRow, now time.Time) {
	th := m.opts.Theme
	room := max(0, c.w-2)
	age := m.recentAge(now, r.At)
	online := m.inboxOnline(r.host)
	if !online {
		age = strings.TrimSpace(m.tr("Offline", "离线") + " " + age)
	}
	if room < ansi.StringWidth(age)+6 {
		age = render.Variant(online, "", "×")
	}
	title := bold(clip(r.Title, room-ansi.StringWidth(age)-1), th.Text) + paint(" "+age, th.Muted)
	meta := r.label
	if r.project != "" {
		hostWidth := max(room/2, room-3-ansi.StringWidth(r.project))
		meta = render.Truncate(meta, hostWidth, "…") + " · " + r.project
	}
	lines := [...]string{title, paint(clip(meta, room), th.Muted), paint(clip(r.Summary, room), th.Text)}
	for k, content := range lines[:c.h] {
		line := "  " + content
		if c.index == m.board.cursor {
			line = render.ActiveSessionRow(content, c.w, th)
		}
		rows[c.y+k] = fit(rows[c.y+k], c.x) + line
	}
}
