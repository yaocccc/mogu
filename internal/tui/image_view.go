package tui

import (
	"io"
	"math/rand/v2"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/render"
	frames "github.com/yaocccc/mogu/internal/tui/render/frame"
	"github.com/yaocccc/mogu/internal/view"
)

// EnableImagePreview arranges a single graphics query at startup. Until a
// matching OK arrives, the optional X11 helper remains the fallback.
func (m *Model) EnableImagePreview(out io.Writer) func() {
	m.kittyQueryID = 1 + rand.IntN(1<<30)
	m.imageLayer = newImageLayer()
	return func() {
		// Tea's event loop has stopped: a pending delete cannot reach it.
		if k := m.kitty; k != nil && k.done != nil {
			_, _ = io.WriteString(out, kittyDelete(k.id))
		}
		m.closeImage()
		m.imageLayer.close()
	}
}

type kittyPreview struct {
	id   int // each preview reserves a fresh pair: sync query, then image
	done chan struct{}
	cell uv.CellSizeEvent
}

// A fresh identity per click ties both the daemon reply and async encoding
// to this one window, even if the same path is opened again.
type imagePreview struct {
	tab      int
	title    string
	fetching bool
	box      imagePlacement
	failed   bool
	syncID   int
	pending  string // encoded graphics waiting for this popup's query reply
}

type imageReady struct {
	preview *imagePreview
	data    string // Kitty command, empty for the helper
	image   view.Image
	valid   bool
}

func (m *Model) canPreviewImage(x, y int, file bool) bool {
	if m.width < 10 || m.height < 8 || (m.kitty == nil && !m.imageLayer.available()) {
		return false
	}
	if _, _, ok := m.transcriptCell(x, y, true); !ok {
		return false
	}
	return !file || m.conn != nil && m.cur.ready && m.cur.session != "" && slices.Contains(m.info.Features, proto.FeatureFilePreview)
}

func (m *Model) attachmentAt(x, y int) (render.ImageLink, bool) {
	col, row, ok := m.transcriptCell(x, y, false)
	if !ok {
		return render.ImageLink{}, false
	}
	links := m.cur.doc.ImageLinks
	i := sort.Search(len(links), func(i int) bool {
		return links[i].Row > row || links[i].Row == row && links[i].End > col
	})
	if i == len(links) || links[i].Row != row || links[i].Start > col {
		return render.ImageLink{}, false
	}
	return links[i], true
}

func (m *Model) openImage(x, y int, link render.ImageLink, file string) tea.Cmd {
	if !m.canPreviewImage(x, y, file != "") {
		return nil
	}
	// Reserve a border on every side and one row for the close hint.
	w, h := m.width*4/5, m.height*4/5
	t := m.cur
	p := &imagePreview{tab: t.id, box: imagePlacement{
		X: (m.width-w)/2 + 1, Y: (m.height-h)/2 + 1, Width: w - 2, Height: h - 3,
	}}
	m.preview = p
	if file != "" {
		p.title = path.Base(file)
		p.fetching = true
		epoch := t.epoch
		return m.call(request{method: proto.MethodFSPreview, tab: t.id, session: t.session, preview: p},
			proto.FSPreviewParams{Session: t.session, BindingEpoch: &epoch, Path: file})
	}
	p.title = "image" + strconv.Itoa(link.ImageIndex+1)
	return m.prepareImage(t.attachment(link))
}

// Keep validation and encoding off the event loop. Neither backend sees a
// daemon path: only the bytes returned by fs.preview or a saved attachment.
func (m *Model) prepareImage(img view.Image) tea.Cmd {
	p := m.preview
	box := p.box
	box.Image = img
	if k := m.kitty; k != nil {
		k.id += 2
		p.syncID = k.id - 1
		id, cell := k.id, k.cell
		return func() tea.Msg {
			data := kittyDraw(id, box, cell)
			return imageReady{p, data, img, data != ""}
		}
	}
	return func() tea.Msg {
		return imageReady{preview: p, image: img, valid: previewImageBytes(img) != nil}
	}
}

func (m *Model) kittyReply(reply uv.KittyGraphicsEvent) tea.Cmd {
	id, ok := reply.Options.ID, string(reply.Payload) == "OK"
	if id != 0 && id == m.kittyQueryID {
		m.kittyQueryID = 0
		if ok {
			m.kitty = &kittyPreview{id: id}
			return tea.Raw(ansi.WindowOp(16)) // Request terminal cell size in pixels.
		}
		return nil
	}
	k := m.kitty
	if k == nil || !m.imageVisible() {
		return nil
	}
	p := m.preview
	switch {
	case p.pending != "" && id == p.syncID:
		data := p.pending
		p.pending = ""
		if ok {
			// View may dismiss the popup too. Keep deletion in the same
			// sequence so even an immediate Esc cannot overtake the draw.
			imageID, done := k.id, make(chan struct{})
			k.done = done
			return tea.Sequence(tea.Raw(data), func() tea.Msg {
				<-done
				return tea.RawMsg{Msg: kittyDelete(imageID)}
			})
		}
	case k.done != nil && id == k.id && !ok:
		close(k.done)
	default:
		return nil
	}
	m.kitty = nil
	m.showFallback()
	return nil
}

func (m *Model) imageGraphics(msg tea.Msg) tea.Cmd {
	switch v := msg.(type) {
	case uv.KittyGraphicsEvent:
		return m.kittyReply(v)
	case uv.CellSizeEvent:
		if m.kitty != nil && v.Width > 0 && v.Height > 0 {
			m.kitty.cell = v
		}
	case imageReady:
		if v.preview != m.preview || !m.imageVisible() {
			return nil
		}
		p := m.preview
		if p.box.Image.Data != "" {
			return nil // Already prepared; never repaint a displayed image.
		}
		if p.failed || !v.valid {
			p.failed = true
			return nil
		}
		p.box.Image = v.image
		if v.data == "" {
			m.showFallback()
			return nil
		}
		// Tea renders this final (no loading text) view before processing
		// the RawMsg. Each tick flushes raw output then the frame, so a
		// draw sent in response to this query must land on a later tick.
		p.pending = v.data
		return tea.Raw(kittyQuery(p.syncID))
	}
	return nil
}

func (m *Model) showFallback() {
	if m.imageVisible() {
		if !m.imageLayer.available() {
			m.preview.failed = true
			return
		}
		m.imageLayer.show(m.preview.box)
	}
}

func (m *Model) closeImage() {
	if m.preview == nil {
		return
	}
	m.preview = nil
	if k := m.kitty; k != nil && k.done != nil {
		close(k.done)
		k.done = nil
	}
	m.imageLayer.show(imagePlacement{})
}

func (m *Model) imageVisible() bool {
	if m.preview == nil {
		return false
	}
	if m.cur == nil || m.cur.id != m.preview.tab || m.top() != nil || m.terminalVisible() || m.form != nil || m.picker != nil {
		m.closeImage()
		return false
	}
	return true
}

// Consume input while the full-screen overlay is up, but keep processing
// daemon events, terminal capability replies and resize notifications.
func (m *Model) imageInput(msg tea.Msg) bool {
	switch v := msg.(type) {
	case tea.KeyPressMsg:
		if v.Code == tea.KeyEsc {
			m.closeImage()
		}
	case tea.MouseClickMsg:
		m.side.pointerKnown, m.side.pointerX, m.side.pointerY = true, v.X, v.Y
		if v.Button == tea.MouseLeft {
			m.closeImage()
		}
	case tea.MouseMotionMsg:
		m.side.pointerKnown, m.side.pointerX, m.side.pointerY = true, v.X, v.Y
	case tea.MouseReleaseMsg, tea.MouseWheelMsg, tea.PasteMsg, tea.KeyReleaseMsg:
	case tea.WindowSizeMsg, tea.BlurMsg:
		m.closeImage()
		return false
	default:
		return false
	}
	return true
}

func (m *Model) overlayImage(rows []string) {
	p := m.preview
	b := p.box
	box := make([]string, b.Height+3)
	blank := strings.Repeat(" ", b.Width)
	for i := 1; i <= b.Height; i++ {
		box[i] = blank
	}
	hint := m.tr("Esc or click to close", "Esc 或点击关闭")
	status := m.tr("Loading…", "加载中…")
	if p.failed {
		status = m.tr("Cannot preview image", "无法预览图片")
	}
	if b.Image.Data == "" {
		box[1+b.Height/2] = clip(status, b.Width)
	} else if p.failed {
		// A display error can race the pending delete. Keep the failure
		// outside the cells reserved for the image.
		hint = status + " · " + hint
	}
	box[len(box)-2] = paint(fit(hint, b.Width), m.opts.Theme.Muted)
	frames.Outline("popup", box, b.Width+2, true, ansi.Truncate(p.title, b.Width-3, "…"), m.opts.Theme)
	overlay(rows, box, b.X-1, b.Y-1, m.width)
}

// Resolve bytes on click without copying the transcript plus its pending echo.
func (t *tab) attachment(link render.ImageLink) view.Image {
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
