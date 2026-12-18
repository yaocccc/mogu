package tui

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/yaocccc/mogu/internal/view"
	_ "golang.org/x/image/webp"
)

// imagePlacement uses absolute, zero-based terminal cells.
type imagePlacement struct {
	Image               view.Image
	X, Y, Width, Height int
}

// The UI is the sole producer. Only the worker touches the filesystem or the
// helper pipe. A newer preview (including hide) replaces any queued request.
type imageLayer struct {
	path   string
	last   imagePlacement
	frames chan imagePlacement
	cancel context.CancelFunc
	done   chan struct{}
}

func newImageLayer() *imageLayer {
	if runtime.GOOS != "linux" || os.Getenv("DISPLAY") == "" {
		return nil
	}
	path, err := exec.LookPath("ueberzugpp")
	if err != nil {
		return nil
	}
	return &imageLayer{path: path, frames: make(chan imagePlacement, 1), done: make(chan struct{})}
}

func (l *imageLayer) available() bool {
	if l == nil {
		return false
	}
	select {
	case <-l.done:
		return false
	default:
		return true
	}
}

func (l *imageLayer) show(p imagePlacement) {
	if p.Width <= 0 || p.Height <= 0 || p.X < 0 || p.Y < 0 || p.Image.Data == "" {
		p = imagePlacement{}
	}
	if l == nil || l.last == p {
		return
	}
	if !l.available() {
		l.last = imagePlacement{}
		return
	}
	if l.cancel == nil {
		ctx, cancel := context.WithCancel(context.Background())
		l.cancel = cancel
		go l.run(ctx)
	}
	l.last = p
	select {
	case <-l.frames:
	default:
	}
	l.frames <- p
}

func (l *imageLayer) close() {
	if l != nil && l.cancel != nil {
		l.cancel()
		<-l.done
	}
}

func (l *imageLayer) run(ctx context.Context) {
	defer close(l.done)
	dir, err := os.MkdirTemp("", "mogu-images-")
	if err != nil {
		return
	}
	defer os.RemoveAll(dir)

	cmd := exec.CommandContext(ctx, l.path, "layer", "--no-cache", "-o", "x11")
	in, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	// EOF normally lets ueberzugpp remove its windows and socket. Bound the
	// wait even if it stopped consuming input. stdout/stderr stay on /dev/null.
	cmd.Cancel = in.Close
	cmd.WaitDelay = time.Second
	if cmd.Start() != nil {
		in.Close()
		return
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	defer func() {
		l.cancel()
		<-exited
	}()

	enc := json.NewEncoder(in)
	const id = "mogu-preview"
	var active imagePlacement
	var path string
	for {
		var p imagePlacement
		select {
		case <-exited:
			return
		case <-ctx.Done():
			return
		case p = <-l.frames:
		}
		if active == p {
			continue
		}
		if path != "" && active.Image != p.Image {
			if enc.Encode(map[string]string{"action": "remove", "identifier": id}) != nil {
				return
			}
			_ = os.Remove(path)
			path, active = "", imagePlacement{}
		}
		if p.Image.Data == "" {
			continue
		}
		if path == "" {
			path, err = writeLayerImage(dir, p.Image)
			if err != nil {
				return
			}
			if path == "" {
				continue // Invalid attachment.
			}
			// The window may have closed while we were decoding.
			if ctx.Err() != nil || len(l.frames) != 0 {
				_ = os.Remove(path)
				path = ""
				continue
			}
		}
		if enc.Encode(map[string]any{
			"action": "add", "identifier": id, "path": path,
			"x": p.X, "y": p.Y, "max_width": p.Width, "max_height": p.Height,
		}) != nil {
			return
		}
		active = p
	}
}

// Limit both compressed bytes and decoded dimensions before either backend
// processes an untrusted attachment. A tiny PNG can describe a huge bitmap.
func previewImageBytes(img view.Image) []byte {
	switch img.MimeType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return nil
	}
	if len(img.Data) > base64.StdEncoding.EncodedLen(clipboardImageBytes) {
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(img.Data)
	if err != nil || len(data) > clipboardImageBytes || http.DetectContentType(data) != img.MimeType {
		return nil
	}
	const maxSide, maxPixels = 16 << 10, 16 << 20
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > maxSide || cfg.Height > maxSide || cfg.Width*cfg.Height > maxPixels {
		return nil
	}
	return data
}

func writeLayerImage(dir string, img view.Image) (string, error) {
	data := previewImageBytes(img)
	if data == nil {
		return "", nil
	}
	file, err := os.CreateTemp(dir, "image-")
	if err != nil {
		return "", err
	}
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return file.Name(), err
}
