package tui

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var pngHeader = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00")

// fakeClipboard serves targets -> data through a fake wl-paste.
func fakeClipboard(t *testing.T, data map[string]string) clipboardReader {
	t.Helper()
	return clipboardReader{
		goos:     "linux",
		getenv:   func(k string) string { return map[string]string{"WAYLAND_DISPLAY": "wayland-0"}[k] },
		lookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		run: func(_ context.Context, limit int, name string, args ...string) ([]byte, error) {
			if name != "wl-paste" {
				t.Fatalf("helper = %s", name)
			}
			if args[0] == "--list-types" {
				var types []string
				for k := range data {
					types = append(types, k)
				}
				return []byte(strings.Join(types, "\n")), nil
			}
			v, ok := data[args[len(args)-1]]
			if !ok {
				return nil, errors.New("no such type")
			}
			if len(v) > limit {
				return nil, errors.New("too large")
			}
			return []byte(v), nil
		},
		readFile: readLocalFile,
	}
}

func TestClipboardUnavailable(t *testing.T) {
	none := func(string) (string, error) { return "", exec.ErrNotFound }
	for name, r := range map[string]clipboardReader{
		"darwin":     {goos: "darwin", getenv: func(string) string { return "x" }, lookPath: none},
		"no display": {goos: "linux", getenv: func(string) string { return "" }, lookPath: func(n string) (string, error) { return n, nil }},
		"no helper":  {goos: "linux", getenv: func(string) string { return "x" }, lookPath: none},
	} {
		if _, err := r.read(context.Background()); !errors.Is(err, ErrClipboardUnavailable) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
}

func TestClipboardXclipFallback(t *testing.T) {
	var calls [][]string
	r := clipboardReader{
		goos:   "linux",
		getenv: func(k string) string { return map[string]string{"WAYLAND_DISPLAY": "w", "DISPLAY": ":0"}[k] },
		lookPath: func(n string) (string, error) {
			if n == "xclip" {
				return n, nil
			}
			return "", exec.ErrNotFound
		},
		run: func(_ context.Context, _ int, name string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{name}, args...))
			if args[3] == "TARGETS" {
				return []byte("TARGETS\nUTF8_STRING\n"), nil
			}
			return []byte("hello"), nil
		},
	}
	got, err := r.read(context.Background())
	if err != nil || got.Text != "hello" || len(got.Images) != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if strings.Join(calls[1], " ") != "xclip -selection clipboard -t UTF8_STRING -o" {
		t.Fatalf("calls = %v", calls)
	}
}

func TestClipboardFilesPreferredOverImageAndText(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "shot.dat") // wrong extension: type is sniffed
	doc := filepath.Join(dir, "my notes.txt")
	if err := os.WriteFile(img, pngHeader, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doc, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	uri := "file://" + strings.ReplaceAll(img, " ", "%20") + "\r\n# comment\nhttp://example.com/x\nfile://otherhost/etc/passwd\nfile://" + strings.ReplaceAll(doc, " ", "%20") + "\n"
	got, err := fakeClipboard(t, map[string]string{
		"text/uri-list": uri,
		"image/png":     string(pngHeader),
		"text/plain":    "ignored",
	}).read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Images) != 1 || got.Images[0].MimeType != "image/png" || got.Images[0].Data != base64.StdEncoding.EncodeToString(pngHeader) {
		t.Fatalf("images = %+v", got.Images)
	}
	if want := mentionPath(doc) + " "; got.Text != want || !strings.HasPrefix(want, "@\"") {
		t.Fatalf("text = %q, want %q", got.Text, want)
	}
}

func TestClipboardGnomeCopiedFiles(t *testing.T) {
	dir := t.TempDir()
	got, err := fakeClipboard(t, map[string]string{
		"x-special/gnome-copied-files": "copy\nfile://" + dir,
	}).read(context.Background())
	if err != nil || got.Text != "@"+dir+" " || len(got.Images) != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestClipboardRawImageSniffed(t *testing.T) {
	got, err := fakeClipboard(t, map[string]string{"image/jpeg": string(pngHeader)}).read(context.Background())
	if err != nil || len(got.Images) != 1 || got.Images[0].MimeType != "image/png" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := fakeClipboard(t, map[string]string{"image/png": "not an image"}).read(context.Background()); err == nil || errors.Is(err, ErrClipboardUnavailable) {
		t.Fatalf("bad image err = %v", err)
	}
}

func TestClipboardTextVerbatimAndEmpty(t *testing.T) {
	text := "  line 1\n@not-a-file \t\n"
	got, err := fakeClipboard(t, map[string]string{"text/plain;charset=utf-8": text}).read(context.Background())
	if err != nil || got.Text != text {
		t.Fatalf("got %q, %v", got.Text, err)
	}
	if _, err := fakeClipboard(t, map[string]string{"application/x-foo": "x"}).read(context.Background()); !errors.Is(err, ErrClipboardEmpty) {
		t.Fatalf("empty err = %v", err)
	}
}

func TestClipboardOversizedAndSpecialFilesBecomeReferences(t *testing.T) {
	r := fakeClipboard(t, nil)
	r.readFile = func(string, int) ([]byte, bool, error) { return pngHeader, false, nil }
	got, err := r.files([]string{"/tmp/big.png"})
	if err != nil || got.Text != "@/tmp/big.png " || len(got.Images) != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	fifo := filepath.Join(t.TempDir(), "pipe")
	if err := exec.Command("mkfifo", fifo).Run(); err != nil {
		t.Skip(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, _, err := readLocalFile(fifo, 10); err == nil {
			t.Error("fifo read should fail")
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("reading a fifo blocked")
	}
}

func TestReadLocalFileLimit(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, make([]byte, 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, ok, err := readLocalFile(p, 100); err != nil || ok || len(data) > 512 {
		t.Fatalf("len=%d ok=%v err=%v", len(data), ok, err)
	}
	if data, ok, err := readLocalFile(p, 1000); err != nil || !ok || len(data) != 1000 {
		t.Fatalf("len=%d ok=%v err=%v", len(data), ok, err)
	}
}

func TestRunClipboardHelperLimitAndTimeout(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	if out, err := runClipboardHelper(context.Background(), 10, "sh", "-c", "printf hi"); err != nil || string(out) != "hi" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if _, err := runClipboardHelper(context.Background(), 10, "sh", "-c", "head -c 100000 /dev/zero"); err == nil {
		t.Fatal("expected limit error")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := runClipboardHelper(ctx, 10, "sh", "-c", "sleep 5"); err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("timeout err=%v after %v", err, time.Since(start))
	}
}
