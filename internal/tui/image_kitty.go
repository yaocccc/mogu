package tui

import (
	"bytes"
	"image"
	"math"
	"strconv"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
	"golang.org/x/image/draw"
)

// Query a single RGB pixel without displaying it. Keyboard protocol support
// alone says nothing about whether the terminal accepts graphics.
func kittyQuery(id int) string {
	if id <= 0 {
		return ""
	}
	return ansi.KittyGraphics([]byte("AAAA"), "a=q", "i="+strconv.Itoa(id), "t=d", "f=24", "s=1", "v=1")
}

func kittyDelete(id int) string {
	if id <= 0 {
		return ""
	}
	// Uppercase I frees the image data as well as its placements.
	return ansi.KittyGraphics(nil, "a=d", "d=I", "i="+strconv.Itoa(id), "q=2")
}

func kittyDraw(id int, p imagePlacement, cell uv.CellSizeEvent) string {
	if id <= 0 || p.X < 0 || p.Y < 0 || p.Width <= 0 || p.Height <= 0 {
		return ""
	}
	data := previewImageBytes(p.Image)
	if data == nil {
		return ""
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds().Empty() {
		return ""
	}

	cw, ch := float64(cell.Width), float64(cell.Height)
	if cw <= 0 || ch <= 0 {
		cw, ch = 12, 24
	}
	w, h := float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
	// Allow a full desktop-sized preview in either orientation, but bound
	// the PNG to 2.3 MP even if the terminal reports absurd cell sizes.
	const maxLong, maxShort = 1920, 1200
	scale := min(1, float64(p.Width)*cw/w, float64(p.Height)*ch/h,
		maxLong/max(w, h), maxShort/min(w, h))
	if scale < 1 {
		r := image.Rect(0, 0, max(1, int(math.Round(w*scale))), max(1, int(math.Round(h*scale))))
		thumb := image.NewNRGBA(r)
		draw.ApproxBiLinear.Scale(thumb, r, img, img.Bounds(), draw.Src, nil)
		img = thumb
	}

	w, h = float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
	cols, rows := max(1, int(math.Round(w/cw))), max(1, int(math.Round(h/ch)))
	// Explicit c/r stretches an unaligned original (even a single pixel)
	// to whole cells. Center its footprint but let Kitty use native pixels.
	native := scale == 1 && (w != float64(cols)*cw || h != float64(rows)*ch)
	if native {
		cols, rows = int(math.Ceil(w/cw)), int(math.Ceil(h/ch))
	}
	x, y := p.X+(p.Width-cols)/2, p.Y+(p.Height-rows)/2
	if native {
		cols, rows = 0, 0
	}
	var out strings.Builder
	out.WriteString(ansi.SaveCursor)
	out.WriteString(ansi.CursorPosition(x+1, y+1))
	err = kitty.EncodeGraphics(&out, img, &kitty.Options{
		Action: kitty.TransmitAndPut, ID: id, Quiet: 1, Format: kitty.PNG,
		Transmission: kitty.Direct, Chunk: true, DoNotMoveCursor: true,
		Columns: cols, Rows: rows, Z: 1,
	})
	if err != nil {
		return ""
	}
	out.WriteString(ansi.RestoreCursor)
	return out.String()
}
