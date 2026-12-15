package tui

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func fakeImageLayer(t *testing.T) (*imageLayer, string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("X11 layer is Linux only")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "commands")
	t.Setenv("PATH", dir)
	t.Setenv("DISPLAY", ":test")
	t.Setenv("LAYER_LOG", log)
	t.Setenv("TMPDIR", dir)
	if newImageLayer().available() {
		t.Fatal("expected fallback without ueberzugpp")
	}
	const script = `#!/bin/sh
[ "$*" = 'layer --no-cache -o x11' ] || exit 2
echo start >> "$LAYER_LOG"
while IFS= read -r line; do
    echo "$line" >> "$LAYER_LOG"
    if [ "$FAIL_LAYER" = yes ]; then exit 1; fi
done
echo end >> "$LAYER_LOG"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ueberzugpp"), []byte(script), 0700))
	layer := newImageLayer()
	if !layer.available() {
		t.Fatal("fake ueberzugpp unavailable")
	}
	t.Cleanup(layer.close)
	return layer, log
}

func layerCommand(t *testing.T, log string, index int) map[string]any {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		data, _ := os.ReadFile(log)
		lines := strings.Split(string(data), "\n")
		if len(lines) > index+1 {
			var cmd map[string]any
			if err := json.Unmarshal([]byte(lines[index]), &cmd); err != nil {
				t.Fatalf("command %d: %v", index, err)
			}
			return cmd
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("missing command %d", index)
	return nil
}

var layerTestPNG = view.Image{MimeType: "image/png", Data: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="}

func TestImageLayer(t *testing.T) {
	layer, log := fakeImageLayer(t)
	layer.show(imagePlacement{})
	if layer.cancel != nil {
		t.Fatal("empty frame started the helper")
	}
	frame := imagePlacement{Image: layerTestPNG, X: 5, Y: 8, Width: 16, Height: 5}
	layer.show(frame)
	add := layerCommand(t, log, 1)
	if add["action"] != "add" || add["x"] != 5.0 || add["y"] != 8.0 || add["max_width"] != 16.0 || add["max_height"] != 5.0 {
		t.Fatalf("unexpected placement: %v", add)
	}
	path := add["path"].(string)
	want, _ := base64.StdEncoding.DecodeString(layerTestPNG.Data)
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(want, got) {
		t.Fatalf("bad image bytes: %v", err)
	}
	for _, name := range []string{path, filepath.Dir(path)} {
		if info, err := os.Stat(name); err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatalf("not private: %s", name)
		}
	}
	layer.show(frame)
	frame.Y--
	layer.show(frame)
	move := layerCommand(t, log, 2)
	if move["path"] != path || move["identifier"] != add["identifier"] || move["y"] != 7.0 {
		t.Fatalf("scroll did not reuse file: %v", move)
	}
	layer.show(imagePlacement{})
	remove := layerCommand(t, log, 3)
	if remove["action"] != "remove" || remove["identifier"] != add["identifier"] {
		t.Fatalf("wrong removal: %v", remove)
	}
	layer.show(frame)
	reopened := layerCommand(t, log, 4)
	frame.Image.Data += "\n" // distinct attachment with the same valid bytes
	layer.show(frame)
	removed, next := layerCommand(t, log, 5), layerCommand(t, log, 6)
	if removed["action"] != "remove" || next["action"] != "add" || next["identifier"] != add["identifier"] {
		t.Fatal("switch did not replace the single hover image")
	}
	if _, err := os.Stat(reopened["path"].(string)); !os.IsNotExist(err) {
		t.Fatal("switched image still on disk")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("hidden image still on disk")
	}
	layer.close()
	data, _ := os.ReadFile(log)
	if !bytes.HasSuffix(data, []byte("end\n")) || bytes.Count(data, []byte("start\n")) != 1 {
		t.Fatal("expected one process with clean EOF")
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("image directory leaked")
	}
}

func TestImageLayerExit(t *testing.T) {
	layer, log := fakeImageLayer(t)
	t.Setenv("FAIL_LAYER", "yes")
	frame := imagePlacement{Image: layerTestPNG, Width: 8, Height: 5}
	layer.show(frame)
	add := layerCommand(t, log, 1)
	select {
	case <-layer.done:
	case <-time.After(3 * time.Second):
		t.Fatal("helper exit not noticed")
	}
	layer.show(imagePlacement{})
	layer.show(frame)
	if layer.available() {
		t.Fatal("failed layer was re-enabled")
	}
	if _, err := os.Stat(add["path"].(string)); !os.IsNotExist(err) {
		t.Fatal("failed layer leaked an image")
	}
}

func TestImageLayerLatestRequest(t *testing.T) {
	// Simulate a busy worker without starting a subprocess.
	l := &imageLayer{frames: make(chan imagePlacement, 1), cancel: func() {}}
	p := imagePlacement{Image: layerTestPNG, Width: 16, Height: 5}
	l.show(p)
	if <-l.frames != p {
		t.Fatal("missing first request")
	}
	l.show(p)
	if len(l.frames) != 0 {
		t.Fatal("queued duplicate request")
	}
	p.X++
	l.show(p)
	l.show(imagePlacement{})
	if <-l.frames != (imagePlacement{}) {
		t.Fatal("hide did not supersede queued image")
	}
}

func BenchmarkImageLayerShow(b *testing.B) {
	for name, p := range map[string]imagePlacement{
		"hidden":    {},
		"unchanged": {Image: layerTestPNG, Width: 16, Height: 5},
	} {
		b.Run(name, func(b *testing.B) {
			l := &imageLayer{last: p}
			b.ReportAllocs()
			for b.Loop() {
				l.show(p)
			}
		})
	}
}

func TestImageLayerRejectsInvalidData(t *testing.T) {
	dir := t.TempDir()
	for _, img := range []view.Image{
		{MimeType: "image/png", Data: "not base64"},
		{MimeType: "image/png", Data: base64.StdEncoding.EncodeToString([]byte("/tmp/example"))},
		{MimeType: "text/plain", Data: layerTestPNG.Data},
		{MimeType: "image/jpeg", Data: layerTestPNG.Data},
	} {
		if path, err := writeLayerImage(dir, img); err != nil || path != "" {
			t.Fatal("invalid image was not skipped")
		}
	}
}
