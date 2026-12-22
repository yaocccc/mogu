package tui

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi/kitty"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestKittyImageCommands(t *testing.T) {
	if got := kittyQuery(42); got != "\x1b_Ga=q,i=42,t=d,f=24,s=1,v=1;AAAA\x1b\\" {
		t.Fatalf("unexpected capability probe: %q", got)
	}
	if got := kittyDelete(42); got != "\x1b_Ga=d,d=I,i=42,q=2\x1b\\" || kittyDelete(0) != "" {
		t.Fatalf("delete must free only the selected image: %q", got)
	}
}

func TestKittyDrawChunks(t *testing.T) {
	// A noisy image stays larger than one chunk even after downscaling.
	src := image.NewGray(image.Rect(0, 0, 768, 240))
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range src.Pix {
		src.Pix[i] = byte(rng.Uint32())
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, src))
	p := imagePlacement{X: 4, Y: 3, Width: 32, Height: 10, Image: view.Image{
		MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(buf.Bytes()),
	}}
	seq := kittyDraw(42, p, uv.CellSizeEvent{})
	body, moved := strings.CutPrefix(seq, "\x1b7\x1b[6;5H\x1b_G")
	body, restored := strings.CutSuffix(body, "\x1b\\\x1b8")
	chunks := strings.Split(body, "\x1b\\\x1b_G")
	require.That(t, moved && restored && len(chunks) >= 2, "missing cursor protection, absolute position or chunking")
	var data strings.Builder
	for i, chunk := range chunks {
		info, payload, _ := strings.Cut(chunk, ";")
		if i == 0 {
			var o kitty.Options
			if err := o.UnmarshalText([]byte(info)); err != nil || o.ID != 42 || o.Action != kitty.TransmitAndPut ||
				o.Columns != 32 || o.Rows != 5 || o.Format != kitty.PNG || o.Z <= 0 || !strings.Contains(info, "C=1") {
				t.Fatalf("incorrect Kitty placement: %s", info)
			}
		}
		more := "m=1"
		if i == len(chunks)-1 {
			more = "m=0"
		}
		require.Thatf(t, len(payload) <= 4096 && strings.Contains(info, "q=1") && strings.Contains(info, more), "chunk %d: %s, %d bytes", i, info, len(payload))
		data.WriteString(payload)
	}
	thumb, err := png.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data.String())))
	require.Thatf(t, err == nil && thumb.Bounds() == image.Rect(0, 0, 384, 120), "failed to reconstruct scaled PNG: %v", err)
}

func TestKittyDrawCellSize(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		src, box, cell, pixels, cells image.Point
	}{
		{"wide", image.Pt(2400, 900), image.Pt(100, 32), image.Pt(12, 20), image.Pt(1200, 450), image.Pt(100, 23)},
		{"tall", image.Pt(900, 1800), image.Pt(101, 40), image.Pt(10, 20), image.Pt(400, 800), image.Pt(40, 40)},
		{"no report", image.Pt(1800, 900), image.Pt(80, 24), image.Point{}, image.Pt(960, 480), image.Pt(80, 20)},
		{"small", image.Pt(120, 72), image.Pt(80, 24), image.Point{}, image.Pt(120, 72), image.Pt(10, 3)},
		{"tiny box", image.Pt(600, 400), image.Pt(1, 1), image.Pt(12, 24), image.Pt(12, 8), image.Pt(1, 1)},
		{"reported", image.Pt(600, 400), image.Pt(32, 10), image.Pt(13, 16), image.Pt(240, 160), image.Pt(18, 10)},
		{"bogus report", image.Pt(3200, 1600), image.Pt(32, 10), image.Pt(13000, 16000), image.Pt(1920, 960), image.Pt(1, 1)},
		{"huge box", image.Pt(2000, 2500), image.Pt(400, 180), image.Pt(10, 20), image.Pt(1200, 1500), image.Pt(120, 75)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			require.NoError(t, png.Encode(&buf, image.NewGray(image.Rectangle{Max: tc.src})))
			p := imagePlacement{X: 4, Y: 3, Width: tc.box.X, Height: tc.box.Y, Image: view.Image{
				MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(buf.Bytes()),
			}}
			seq := kittyDraw(1, p, uv.CellSizeEvent{Width: tc.cell.X, Height: tc.cell.Y})
			pos, body, _ := strings.Cut(seq, "\x1b_G")
			var row, col int
			_, err := fmt.Sscanf(pos, "\x1b7\x1b[%d;%dH", &row, &col)
			require.NoError(t, err)
			var opts kitty.Options
			var data strings.Builder
			body = strings.TrimSuffix(body, "\x1b\\\x1b8")
			for i, chunk := range strings.Split(body, "\x1b\\\x1b_G") {
				info, payload, _ := strings.Cut(chunk, ";")
				if i == 0 {
					require.NoError(t, opts.UnmarshalText([]byte(info)))
				}
				data.WriteString(payload)
			}
			img, err := png.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data.String())))
			require.NoError(t, err)
			if got := img.Bounds().Size(); got != tc.pixels {
				t.Errorf("PNG dimensions %v, want %v", got, tc.pixels)
			}
			size := image.Pt(opts.Columns, opts.Rows)
			left := image.Pt(col-1-p.X, row-1-p.Y)
			right := tc.box.Sub(left).Sub(size)
			delta := left.Sub(right)
			if size != tc.cells || left.X < 0 || left.Y < 0 || right.X < 0 || right.Y < 0 ||
				delta.X < -1 || delta.X > 1 || delta.Y < -1 || delta.Y > 1 {
				t.Errorf("placement %v, margins %v and %v; want centered %v in %v", size, left, right, tc.cells, tc.box)
			}
		})
	}
}

func TestKittyDrawValidation(t *testing.T) {
	p := imagePlacement{Width: 12, Height: 4}
	var jpg bytes.Buffer
	require.NoError(t, jpeg.Encode(&jpg, image.NewGray(image.Rect(0, 0, 1, 1)), nil))
	for _, img := range []view.Image{
		layerTestPNG,
		{MimeType: "image/jpeg", Data: base64.StdEncoding.EncodeToString(jpg.Bytes())},
		{MimeType: "image/gif", Data: "R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw=="},
		{MimeType: "image/webp", Data: "UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA=="},
	} {
		p.Image = img
		seq := kittyDraw(1, p, uv.CellSizeEvent{})
		// A 1x1 pixel image needs native placement: c/r would stretch it to a full cell.
		require.Thatf(t, strings.HasPrefix(seq, "\x1b7\x1b[2;6H\x1b_G") && !strings.Contains(seq, ",c=") && !strings.Contains(seq, ",r="), "not centered at native size: %s", img.MimeType)
	}
	for _, img := range []view.Image{
		{MimeType: "image/jpeg", Data: layerTestPNG.Data},
		{MimeType: "image/png", Data: layerTestPNG.Data + "\x1b\\"},
		{MimeType: "image/png", Data: layerTestPNG.Data[:48]},
	} {
		p.Image = img
		require.That(t, kittyDraw(1, p, uv.CellSizeEvent{}) == "", "unsafe or invalid attachment accepted")
	}
	// A valid 8192x8192 GIF header; refuse before decoding pixels.
	header := []byte("GIF89a\x00\x20\x00\x20\x00\x00\x00")
	p.Image = view.Image{MimeType: "image/gif", Data: base64.StdEncoding.EncodeToString(header)}
	require.That(t, previewImageBytes(p.Image) == nil && kittyDraw(1, p, uv.CellSizeEvent{}) == "", "oversized bitmap accepted")
}
