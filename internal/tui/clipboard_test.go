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

	"github.com/yaocccc/mogu/internal/require"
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
			require.Thatf(t, name == "wl-paste", "helper = %s", name)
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
	t.Parallel()
	none := func(string) (string, error) { return "", exec.ErrNotFound }
	for name, r := range map[string]clipboardReader{
		"darwin":     {goos: "darwin", getenv: func(string) string { return "x" }, lookPath: none},
		"no display": {goos: "linux", getenv: func(string) string { return "" }, lookPath: func(n string) (string, error) { return n, nil }},
		"no helper":  {goos: "linux", getenv: func(string) string { return "x" }, lookPath: none},
	} {
		_, err := r.read(context.Background())
		require.Thatf(t, errors.Is(err, ErrClipboardUnavailable), "%s: err = %v", name, err)
	}
}

func TestClipboardXclipFallback(t *testing.T) {
	t.Parallel()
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
	require.Thatf(t, err == nil && got.Text == "hello" && len(got.Images) == 0, "got %+v, %v", got, err)
	require.Thatf(t, strings.Join(calls[1], " ") == "xclip -selection clipboard -t UTF8_STRING -o", "calls = %v", calls)
}

func TestClipboardFilesPreferredOverImageAndText(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	img := filepath.Join(dir, "shot.dat") // wrong extension: type is sniffed
	doc := filepath.Join(dir, "my notes.txt")
	require.NoError(t, os.WriteFile(img, pngHeader, 0o600))
	require.NoError(t, os.WriteFile(doc, []byte("hi"), 0o600))
	uri := "file://" + strings.ReplaceAll(img, " ", "%20") + "\r\n# comment\nhttp://example.com/x\nfile://otherhost/etc/passwd\nfile://" + strings.ReplaceAll(doc, " ", "%20") + "\n"
	got, err := fakeClipboard(t, map[string]string{
		"text/uri-list": uri,
		"image/png":     string(pngHeader),
		"text/plain":    "ignored",
	}).read(context.Background())
	require.NoError(t, err)
	require.Thatf(t, len(got.Images) == 1 && got.Images[0].MimeType == "image/png" && got.Images[0].Data == base64.StdEncoding.EncodeToString(pngHeader), "images = %+v", got.Images)
	want := mentionPath(doc) + " "
	require.Thatf(t, got.Text == want && strings.HasPrefix(want, "@\""), "text = %q, want %q", got.Text, want)
}

func TestClipboardGnomeCopiedFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	got, err := fakeClipboard(t, map[string]string{
		"x-special/gnome-copied-files": "copy\nfile://" + dir,
	}).read(context.Background())
	require.Thatf(t, err == nil && got.Text == "@"+dir+" " && len(got.Images) == 0, "got %+v, %v", got, err)
}

func TestClipboardRawImageSniffed(t *testing.T) {
	t.Parallel()
	got, err := fakeClipboard(t, map[string]string{"image/jpeg": string(pngHeader)}).read(context.Background())
	require.Thatf(t, err == nil && len(got.Images) == 1 && got.Images[0].MimeType == "image/png", "got %+v, %v", got, err)
	_, err = fakeClipboard(t, map[string]string{"image/png": "not an image"}).read(context.Background())
	require.Thatf(t, err != nil && !errors.Is(err, ErrClipboardUnavailable), "bad image err = %v", err)
}

func TestClipboardTextVerbatimAndEmpty(t *testing.T) {
	t.Parallel()
	text := "  line 1\n@not-a-file \t\n"
	got, err := fakeClipboard(t, map[string]string{"text/plain;charset=utf-8": text}).read(context.Background())
	require.Thatf(t, err == nil && got.Text == text, "got %q, %v", got.Text, err)
	_, err = fakeClipboard(t, map[string]string{"application/x-foo": "x"}).read(context.Background())
	require.Thatf(t, errors.Is(err, ErrClipboardEmpty), "empty err = %v", err)
}

func TestClipboardOversizedAndSpecialFilesBecomeReferences(t *testing.T) {
	t.Parallel()
	r := fakeClipboard(t, nil)
	r.readFile = func(string, int) ([]byte, bool, error) { return pngHeader, false, nil }
	got, err := r.files([]string{"/tmp/big.png"})
	require.Thatf(t, err == nil && got.Text == "@/tmp/big.png " && len(got.Images) == 0, "got %+v, %v", got, err)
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
	t.Parallel()
	p := filepath.Join(t.TempDir(), "f")
	require.NoError(t, os.WriteFile(p, make([]byte, 1000), 0o600))
	data, ok, err := readLocalFile(p, 100)
	require.Thatf(t, err == nil && !ok && len(data) <= 512, "len=%d ok=%v err=%v", len(data), ok, err)
	data, ok, err = readLocalFile(p, 1000)
	require.Thatf(t, err == nil && ok && len(data) == 1000, "len=%d ok=%v err=%v", len(data), ok, err)
}

func TestRunClipboardHelperLimitAndTimeout(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	out, err := runClipboardHelper(context.Background(), 10, "sh", "-c", "printf hi")
	require.Thatf(t, err == nil && string(out) == "hi", "out=%q err=%v", out, err)
	_, err = runClipboardHelper(context.Background(), 10, "sh", "-c", "head -c 100000 /dev/zero")
	require.That(t, err != nil, "expected limit error")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = runClipboardHelper(ctx, 10, "sh", "-c", "sleep 5")
	require.Thatf(t, err != nil && time.Since(start) <= 2*time.Second, "timeout err=%v after %v", err, time.Since(start))
}
