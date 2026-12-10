package tui

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/yaocccc/mogu/internal/view"
)

// Clipboard limits. Helper output and local file reads are always bounded so a
// misbehaving helper or a huge/special file can't stall or exhaust the TUI.
const (
	clipboardTimeout    = 3 * time.Second
	clipboardImageBytes = 20 << 20 // raw image bytes before base64
	clipboardTextBytes  = 4 << 20
	clipboardListBytes  = 256 << 10 // TARGETS / uri-list output
	clipboardMaxFiles   = 64
)

var (
	// ErrClipboardUnavailable means no native clipboard helper can be used
	// (non-Linux, no display, wl-paste/xclip missing). Callers should fall back
	// to the terminal clipboard (tea.ReadClipboard / OSC 52).
	ErrClipboardUnavailable = errors.New("native clipboard unavailable")
	// ErrClipboardEmpty means the helper ran but offered nothing usable.
	ErrClipboardEmpty = errors.New("clipboard has no file, image or text")
)

// ClipboardContent is what a paste should insert. Text is inserted into the
// editor verbatim (for copied files it holds @path references, one per file,
// space separated); Images are attachments with base64 data. Files are only
// read on this machine; references are paths, never uploads.
type ClipboardContent struct {
	Text   string
	Images []view.Image
}

// ReadClipboard reads the system clipboard via wl-paste (Wayland) or xclip
// (X11), preferring copied files, then raw images, then plain text.
func ReadClipboard(ctx context.Context) (ClipboardContent, error) {
	return clipboardReader{
		goos:     runtime.GOOS,
		getenv:   os.Getenv,
		lookPath: exec.LookPath,
		run:      runClipboardHelper,
		readFile: readLocalFile,
	}.read(ctx)
}

type clipboardReader struct {
	goos     string
	getenv   func(string) string
	lookPath func(string) (string, error)
	// run executes a helper with a byte limit; output over limit is an error.
	run func(ctx context.Context, limit int, name string, args ...string) ([]byte, error)
	// readFile reads a regular file up to limit bytes; ok=false when the file
	// exceeds limit (data then holds only the sniff prefix).
	readFile func(path string, limit int) (data []byte, ok bool, err error)
}

type clipboardTool struct {
	name    string
	targets []string
	get     func(target string) []string
}

func (c clipboardReader) tool() (clipboardTool, error) {
	if c.goos != "linux" {
		return clipboardTool{}, ErrClipboardUnavailable
	}
	if c.getenv("WAYLAND_DISPLAY") != "" {
		if _, err := c.lookPath("wl-paste"); err == nil {
			return clipboardTool{"wl-paste", []string{"--list-types"}, func(t string) []string {
				return []string{"--no-newline", "--type", t}
			}}, nil
		}
	}
	if c.getenv("DISPLAY") != "" {
		if _, err := c.lookPath("xclip"); err == nil {
			return clipboardTool{"xclip", []string{"-selection", "clipboard", "-t", "TARGETS", "-o"}, func(t string) []string {
				return []string{"-selection", "clipboard", "-t", t, "-o"}
			}}, nil
		}
	}
	return clipboardTool{}, ErrClipboardUnavailable
}

func (c clipboardReader) read(ctx context.Context) (ClipboardContent, error) {
	tool, err := c.tool()
	if err != nil {
		return ClipboardContent{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, clipboardTimeout)
	defer cancel()
	out, err := c.run(ctx, clipboardListBytes, tool.name, tool.targets...)
	if err != nil {
		return ClipboardContent{}, fmt.Errorf("%s: list types: %w", tool.name, err)
	}
	targets := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			targets[t] = true
		}
	}
	get := func(target string, limit int) ([]byte, error) {
		data, err := c.run(ctx, limit, tool.name, tool.get(target)...)
		if err != nil {
			return nil, fmt.Errorf("%s: read %s: %w", tool.name, target, err)
		}
		return data, nil
	}

	for _, target := range []string{"x-special/gnome-copied-files", "text/uri-list"} {
		if !targets[target] {
			continue
		}
		data, err := get(target, clipboardListBytes)
		if err != nil {
			return ClipboardContent{}, err
		}
		if paths := fileURIs(string(data), target != "text/uri-list"); len(paths) > 0 {
			return c.files(paths)
		}
	}
	for _, target := range []string{"image/png", "image/jpeg", "image/gif", "image/webp"} {
		if !targets[target] {
			continue
		}
		data, err := get(target, clipboardImageBytes)
		if err != nil {
			return ClipboardContent{}, err
		}
		img, err := clipboardImage(data)
		if err != nil {
			return ClipboardContent{}, err
		}
		return ClipboardContent{Images: []view.Image{img}}, nil
	}
	for _, target := range []string{"text/plain;charset=utf-8", "UTF8_STRING", "text/plain", "STRING", "TEXT"} {
		if !targets[target] {
			continue
		}
		data, err := get(target, clipboardTextBytes)
		if err != nil {
			return ClipboardContent{}, err
		}
		if len(data) == 0 {
			break
		}
		return ClipboardContent{Text: string(data)}, nil
	}
	return ClipboardContent{}, ErrClipboardEmpty
}

// files turns local paths into image attachments (sniffed by content) or
// @path references for everything else.
func (c clipboardReader) files(paths []string) (ClipboardContent, error) {
	var out ClipboardContent
	var refs []string
	for _, p := range paths {
		data, ok, err := c.readFile(p, clipboardImageBytes)
		if err == nil && ok {
			if img, ierr := clipboardImage(data); ierr == nil {
				out.Images = append(out.Images, img)
				continue
			}
		}
		// Unreadable, special, oversized or non-image: reference by path.
		refs = append(refs, mentionPath(p))
	}
	out.Text = strings.Join(refs, " ")
	if len(refs) > 0 {
		out.Text += " "
	}
	return out, nil
}

// fileURIs parses text/uri-list (or gnome-copied-files whose first line is
// the "copy"/"cut" verb) into local absolute paths.
func fileURIs(s string, gnome bool) []string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if gnome && len(lines) > 0 && (lines[0] == "copy" || lines[0] == "cut") {
		lines = lines[1:]
	}
	var paths []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		u, err := url.Parse(line)
		if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") || !filepath.IsAbs(u.Path) {
			continue
		}
		paths = append(paths, filepath.Clean(u.Path))
		if len(paths) == clipboardMaxFiles {
			break
		}
	}
	return paths
}

// mentionPath renders an @reference, quoting paths with spaces or quotes the
// same way @file completion does.
func mentionPath(p string) string {
	if strings.IndexFunc(p, unicode.IsSpace) >= 0 || strings.ContainsAny(p, "\"'\\") {
		return "@\"" + strings.ReplaceAll(strings.ReplaceAll(p, "\\", "\\\\"), "\"", "\\\"") + "\""
	}
	return "@" + p
}

// clipboardImage sniffs the real type; helpers may mislabel targets.
func clipboardImage(data []byte) (view.Image, error) {
	if len(data) == 0 {
		return view.Image{}, ErrClipboardEmpty
	}
	if len(data) > clipboardImageBytes {
		return view.Image{}, fmt.Errorf("clipboard image exceeds %d MiB", clipboardImageBytes>>20)
	}
	switch mime := http.DetectContentType(data); mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return view.Image{Data: base64.StdEncoding.EncodeToString(data), MimeType: mime}, nil
	default:
		return view.Image{}, fmt.Errorf("unsupported clipboard image type %s", mime)
	}
}

// limitedBuffer deliberately doesn't embed bytes.Buffer: a promoted ReadFrom
// would let io.Copy bypass the limit.
type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); len(p) > room {
		b.exceeded = true
		return 0, errors.New("clipboard output too large")
	}
	return b.buf.Write(p)
}

func runClipboardHelper(ctx context.Context, limit int, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out := &limitedBuffer{limit: limit}
	cmd.Stdout = out
	cmd.Stdin = nil
	cmd.WaitDelay = 500 * time.Millisecond
	err := cmd.Run()
	if out.exceeded {
		return nil, fmt.Errorf("output exceeds %d bytes", limit)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	return out.buf.Bytes(), nil
}

// readLocalFile reads only regular files, opening non-blocking so FIFOs or
// devices swapped in after Stat can't hang the read.
func readLocalFile(path string, limit int) ([]byte, bool, error) {
	if st, err := os.Stat(path); err != nil {
		return nil, false, err
	} else if !st.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%s is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > limit {
		return data[:min(512, len(data))], false, nil
	}
	return data, true, nil
}
