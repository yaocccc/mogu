package tui

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi/kitty"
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
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	p := imagePlacement{X: 4, Y: 3, Width: 32, Height: 10, Image: view.Image{
		MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(buf.Bytes()),
	}}
	seq := kittyDraw(42, p, uv.CellSizeEvent{})
	body, moved := strings.CutPrefix(seq, "\x1b7\x1b[4;5H\x1b_G")
	body, restored := strings.CutSuffix(body, "\x1b\\\x1b8")
	chunks := strings.Split(body, "\x1b\\\x1b_G")
	if !moved || !restored || len(chunks) < 2 {
		t.Fatal("missing cursor protection, absolute position or chunking")
	}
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
		if len(payload) > 4096 || !strings.Contains(info, "q=1") || !strings.Contains(info, more) {
			t.Fatalf("chunk %d: %s, %d bytes", i, info, len(payload))
		}
		data.WriteString(payload)
	}
	thumb, err := png.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data.String())))
	if err != nil || thumb.Bounds() != image.Rect(0, 0, 384, 120) {
		t.Fatalf("failed to reconstruct scaled PNG: %v", err)
	}
}

func TestKittyDrawCellSize(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 600, 400))); err != nil {
		t.Fatal(err)
	}
	p := imagePlacement{Width: 32, Height: 10, Image: view.Image{
		MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(buf.Bytes()),
	}}
	for _, cell := range []uv.CellSizeEvent{{Width: 13, Height: 16}, {Width: 13000, Height: 16000}} {
		seq := kittyDraw(1, p, cell)
		// 10 rows of 16 px fit 240 px across, or 18 columns of 13 px.
		if !strings.Contains(seq, "c=18,r=10") {
			t.Fatalf("incorrect placement for %v", cell)
		}
		_, payload, _ := strings.Cut(seq, "H\x1b_G")
		_, payload, _ = strings.Cut(payload, ";")
		cfg, err := png.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(payload)))
		if err != nil || cfg.Width > 384 || cfg.Height > 240 {
			t.Fatalf("invalid thumbnail for %v: %+v, %v", cell, cfg, err)
		}
	}
}

func TestKittyDrawValidation(t *testing.T) {
	p := imagePlacement{Width: 12, Height: 4}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewGray(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatal(err)
	}
	for _, img := range []view.Image{
		layerTestPNG,
		{MimeType: "image/jpeg", Data: base64.StdEncoding.EncodeToString(jpg.Bytes())},
		{MimeType: "image/gif", Data: "R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw=="},
		{MimeType: "image/webp", Data: "UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA=="},
	} {
		p.Image = img
		if seq := kittyDraw(1, p, uv.CellSizeEvent{}); !strings.Contains(seq, "c=8,r=4") {
			t.Fatalf("cannot place square %s", img.MimeType)
		}
	}
	for _, img := range []view.Image{
		{MimeType: "image/jpeg", Data: layerTestPNG.Data},
		{MimeType: "image/png", Data: layerTestPNG.Data + "\x1b\\"},
		{MimeType: "image/png", Data: layerTestPNG.Data[:48]},
	} {
		p.Image = img
		if kittyDraw(1, p, uv.CellSizeEvent{}) != "" {
			t.Fatal("unsafe or invalid attachment accepted")
		}
	}
	// A valid 8192x8192 GIF header; refuse before decoding pixels.
	header := []byte("GIF89a\x00\x20\x00\x20\x00\x00\x00")
	p.Image = view.Image{MimeType: "image/gif", Data: base64.StdEncoding.EncodeToString(header)}
	if previewImageBytes(p.Image) != nil || kittyDraw(1, p, uv.CellSizeEvent{}) != "" {
		t.Fatal("oversized bitmap accepted")
	}
}
