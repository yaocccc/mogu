package tui

import (
	"io"
	"math/rand/v2"
	"sort"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/tui/render"
	"github.com/yaocccc/mogu/internal/view"
)

// EnableImageHover arranges a single graphics query at startup. Until a
// matching OK arrives, the optional X11 helper remains the fallback.
func (m *Model) EnableImageHover(out io.Writer) func() {
	m.kittyQueryID = 1 + rand.IntN(1<<30)
	m.imageLayer = newImageLayer()
	return func() {
		// Tea's event loop has stopped: a pending delete cannot reach it.
		if k := m.kitty; k != nil && k.done != nil {
			_, _ = io.WriteString(out, kittyDelete(k.id))
		}
		m.hideImageHover()
		m.imageLayer.close()
	}
}

type kittyPreview struct {
	id   int // increment per preview; a late delete cannot erase the next one
	done chan struct{}
	cell uv.CellSizeEvent
}

type kittyReady struct {
	hover *imageHover
	data  string
}

// Each entry has a new identity so a late timer cannot reopen a preview,
// even when the mouse leaves and then returns to the very same marker.
type imageHover struct {
	tab  int
	link render.ImageLink
	box  imagePlacement
}

func (m *Model) trackImageHover(msg tea.Msg) tea.Cmd {
	if reply, ok := msg.(uv.KittyGraphicsEvent); ok {
		id := reply.Options.ID
		if id != 0 && id == m.kittyQueryID {
			m.kittyQueryID = 0
			if string(reply.Payload) == "OK" {
				m.kitty = &kittyPreview{id: id}
				return tea.Raw(ansi.WindowOp(16)) // Request terminal cell size in pixels.
			}
		} else if k := m.kitty; k != nil && k.done != nil && id == k.id && string(reply.Payload) != "OK" {
			close(k.done)
			m.kitty = nil
			m.showFallback()
		}
		return nil
	}
	if m.imageLayer == nil && m.kitty == nil {
		return nil
	}
	switch v := msg.(type) {
	case uv.CellSizeEvent:
		if m.kitty != nil && v.Width > 0 && v.Height > 0 {
			m.kitty.cell = v
		}
		return nil
	case tea.MouseMotionMsg:
		if v.Button != tea.MouseNone {
			break
		}
		target := m.imageUnderPointer()
		if m.imageHover != nil && *m.imageHover == target {
			return nil
		}
		m.hideImageHover()
		if target.box.Width > 0 {
			h := target
			m.imageHover = &h
			return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return &h })
		}
		return nil
	case *imageHover:
		if v != m.imageHover || !m.validateImageHover() {
			return nil
		}
		p := v.box
		p.Image = m.cur.hoverImage(v.link)
		if m.kitty == nil {
			m.imageLayer.show(p)
			return nil
		}
		m.kitty.id++
		id, cell := m.kitty.id, m.kitty.cell
		return func() tea.Msg { return kittyReady{v, kittyDraw(id, p, cell)} }
	case kittyReady:
		if v.hover != m.imageHover || !m.validateImageHover() {
			return nil
		}
		if v.data == "" {
			m.showFallback()
			return nil
		}
		// View can invalidate a hover without returning a command. Signal
		// the second half of the sequence so delete always follows draw.
		id, done := m.kitty.id, make(chan struct{})
		m.kitty.done = done
		return tea.Sequence(tea.Raw(v.data), func() tea.Msg {
			<-done
			return tea.RawMsg{Msg: kittyDelete(id)}
		})
	case tea.MouseClickMsg, tea.MouseReleaseMsg, tea.MouseWheelMsg, tea.KeyPressMsg,
		tea.WindowSizeMsg, tea.BlurMsg, tea.PasteMsg:
	default:
		return nil
	}
	m.hideImageHover()
	return nil
}

func (m *Model) showFallback() {
	if m.validateImageHover() {
		p := m.imageHover.box
		p.Image = m.cur.hoverImage(m.imageHover.link)
		m.imageLayer.show(p)
	}
}

func (m *Model) hideImageHover() {
	if m.imageHover != nil {
		m.imageHover = nil
		if k := m.kitty; k != nil && k.done != nil {
			close(k.done)
			k.done = nil
		}
		m.imageLayer.show(imagePlacement{})
	}
}

func (m *Model) validateImageHover() bool {
	if m.imageHover != nil && *m.imageHover == m.imageUnderPointer() {
		return true
	}
	m.hideImageHover()
	return false
}

func (m *Model) imageUnderPointer() imageHover {
	t, l, s := m.cur, m.lay, &m.side
	if !s.pointerKnown || t == nil || len(t.doc.ImageLinks) == 0 || (m.kitty == nil && !m.imageLayer.available()) ||
		m.sel.dragging || s.tooltip != nil || m.usageHover.shown || m.footerVisible(t) {
		return imageHover{}
	}
	col, row, ok := m.transcriptCell(s.pointerX, s.pointerY, true)
	if !ok {
		return imageHover{}
	}
	links := t.doc.ImageLinks
	i := sort.Search(len(links), func(i int) bool {
		return links[i].Row > row || links[i].Row == row && links[i].End > col
	})
	if i == len(links) || links[i].Row != row || links[i].Start > col {
		return imageHover{}
	}

	// Keep one row clear of the marker on the roomier side. Neither
	// overlay can be clipped by Tea, so stay inside the transcript.
	top, bottom := l.bodyTop, l.bodyTop+l.bodyHeight
	if l.toast.active {
		top = max(top, l.toast.y+l.toast.h)
	}
	above, below := s.pointerY-top-1, bottom-s.pointerY-2
	w, h := min(32, l.mainW-2), min(10, max(above, below))
	if w < 8 || h < 2 {
		return imageHover{}
	}
	x := l.mainX + min(links[i].Start, l.mainW-w-1)
	y := render.Variant(above > below, s.pointerY-h-1, s.pointerY+2)
	return imageHover{tab: t.id, link: links[i], box: imagePlacement{X: x, Y: y, Width: w, Height: h}}
}

// Resolve bytes only once the hover delay has elapsed, without constructing
// a copy of the transcript plus its pending echo.
func (t *tab) hoverImage(link render.ImageLink) view.Image {
	var images []view.Image
	if link.ItemID == echoID && t.echo != nil {
		images = t.echo.images
	} else {
		for i := len(t.snapshot.Items) - 1; i >= 0; i-- {
			if it := &t.snapshot.Items[i]; it.ID == link.ItemID && it.Role == "user" {
				images = it.Images
				break
			}
		}
	}
	if link.ImageIndex >= len(images) {
		return view.Image{}
	}
	return images[link.ImageIndex]
}
