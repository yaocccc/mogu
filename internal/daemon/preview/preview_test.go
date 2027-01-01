//go:build linux

package preview

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestFilePreviewTypes(t *testing.T) {
	cwd := t.TempDir()
	img := image.NewRGBA(image.Rect(0, 0, 2, 3))
	var p, j, g bytes.Buffer
	require.NoError(t, png.Encode(&p, img))
	require.NoError(t, jpeg.Encode(&j, img, nil))
	require.NoError(t, gif.Encode(&g, img, nil))
	webp, err := base64.StdEncoding.DecodeString("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")
	require.NoError(t, err)
	for _, tc := range []struct {
		name, mime string
		data       []byte
	}{
		{"a.png", "image/png", p.Bytes()}, {"a.JPG", "image/jpeg", j.Bytes()}, {"a.jpeg", "image/jpeg", j.Bytes()},
		{"a.gif", "image/gif", g.Bytes()}, {"a.webp", "image/webp", webp},
		{"a.htm", "text/html", []byte("\uFEFF<!doctype html><p>你好")},
		{"a.svg", "image/svg+xml", []byte(`<?xml version="1.0"?><!-- hi --><svg><image href="relative.png"/></svg>`)},
	} {
		require.NoError(t, os.WriteFile(filepath.Join(cwd, tc.name), tc.data, 0600))
		r, err := Read(cwd, tc.name)
		require.NoError(t, err)
		require.That(t, r.Path == tc.name && r.MIMEType == tc.mime && r.Data == base64.StdEncoding.EncodeToString(tc.data), tc.name)
	}
	for name, data := range map[string][]byte{
		"fake.jpg": p.Bytes(), "broken.gif": []byte("GIF89a"), "broken.png": p.Bytes()[:15],
		"a.webp": []byte("RIFF0000WEBPVP8X"), "fake.html": j.Bytes(), "bad.htm": []byte("<p>\xff"),
		"nul.htm": []byte("<html>\x00"), "svg.html": []byte("<!-- plot --><svg/>"), "xml.html": []byte("<rss></rss>"), "plain.txt": []byte("<p>"), "a.png.exe": p.Bytes(),
		"bad.svg": []byte("<html><svg/></html>"), "xml.svg": []byte(`<svg xmlns="urn:other"/>`),
		"text.svg": []byte("not svg <svg/>"), "invalid.svg": []byte("<svg/>\xff"),
	} {
		require.NoError(t, os.WriteFile(filepath.Join(cwd, name), data, 0600))
		r, err := Read(cwd, name)
		require.That(t, r == (Result{}) && err == ErrUnsupported, name)
	}
	for _, size := range [][2]uint16{{0, 1}, {16385, 1}, {4097, 4096}} {
		binary.LittleEndian.PutUint16(g.Bytes()[6:], size[0])
		binary.LittleEndian.PutUint16(g.Bytes()[8:], size[1])
		require.That(t, !validContent("image/gif", g.Bytes()), size)
	}
}

func TestFilePreviewHTMLOpenings(t *testing.T) {
	for _, src := range []string{
		`<meta charset="utf-8"><title>报告</title><h1>结果</h1>`,
		"\uFEFF \n<MAIN>正文</MAIN>", "<section\tid='s'>", "<h2>结果</h2>",
		"<article\nclass=report>", "<meta/><title>Report</title>",
	} {
		if !validContent("text/html", []byte(src)) {
			t.Errorf("rejected HTML opening %q", src)
		}
	}
	for _, src := range []string{
		"<metadata>", "<main-page>", "<section:part>", "<h20>", "<main/extra>",
		"<main", "<meta charset=utf-8", "<section <main>", "</h2>", "text <main>",
		"<?xml version='1.0'?><main/>", "<svg><metadata/></svg>", "<main>\xff", "<h2>\x00",
		"<main " + strings.Repeat(" ", 512) + ">",
	} {
		if validContent("text/html", []byte(src)) {
			t.Errorf("accepted non-HTML opening %q", src)
		}
	}
}

func TestFilePreviewLimits(t *testing.T) {
	cwd := t.TempDir()
	var pngData bytes.Buffer
	require.NoError(t, png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	for name, prefix := range map[string][]byte{"a.png": pngData.Bytes(), "a.html": []byte("<html>"), "a.svg": []byte("<svg/>")} {
		limit := 1 << 20
		if name == "a.png" {
			limit = 8 << 20
		}
		path := filepath.Join(cwd, name)
		require.NoError(t, os.WriteFile(path, append(prefix, bytes.Repeat([]byte{' '}, limit-len(prefix))...), 0600))
		r, err := Read(cwd, name)
		require.NoError(t, err)
		require.That(t, len(r.Data) == base64.StdEncoding.EncodedLen(limit))
		require.NoError(t, os.Truncate(path, int64(limit+1)))
		r, err = Read(cwd, name)
		require.That(t, r == (Result{}) && err == ErrTooLarge)
	}
}

func TestFilePreviewPaths(t *testing.T) {
	base := t.TempDir()
	cwd := filepath.Join(base, "work")
	for _, dir := range []string{cwd + "/sub", cwd + "/.hidden", cwd + "2"} {
		require.NoError(t, os.MkdirAll(dir, 0700))
	}
	for _, name := range []string{"a.html", ".a.html", ".hidden/a.html", "../work2/page.html"} {
		require.NoError(t, os.WriteFile(filepath.Join(cwd, name), []byte("<p>"+name), 0600))
	}
	// Opening a known file requires search, not listing, on its directory.
	require.NoError(t, os.Chmod(cwd+"2", 0100))
	t.Cleanup(func() { require.NoError(t, os.Chmod(cwd+"2", 0700)) })
	for _, tc := range []struct{ path, want string }{
		{cwd + "2/page.html", "../work2/page.html"}, {"../work2/page.html", "../work2/page.html"},
		{"../work/a.html", "a.html"}, {"sub/../a.html", "a.html"}, {cwd + "/sub/../a.html", "a.html"},
		{".hidden/a.html", ".hidden/a.html"}, {".a.html", ".a.html"},
	} {
		r, err := Read(cwd, tc.path)
		if err != nil || r.Path != tc.want || r.Data != base64.StdEncoding.EncodeToString([]byte("<p>"+tc.want)) {
			t.Errorf("preview %q: path %q, error %v, want %q and matching data", tc.path, r.Path, err, tc.want)
		}
	}
}

func TestFilePreviewUnsafe(t *testing.T) {
	base := t.TempDir()
	cwd := filepath.Join(base, "work")
	for _, dir := range []string{cwd, cwd + "2", cwd + "/sub"} {
		require.NoError(t, os.Mkdir(dir, 0700))
		require.NoError(t, os.WriteFile(dir+"/a.html", []byte("<p>private"), 0600))
	}
	for _, name := range []string{"a\n.html", "a\u0085.html", "a\\.html", "a\uFFFD.html", "a\xff.html"} {
		require.NoError(t, os.WriteFile(cwd+"/"+name, []byte("<p>"), 0600))
	}
	require.NoError(t, os.Symlink("sub", cwd+"/dir"))
	require.NoError(t, os.Symlink("a.html", cwd+"/link.html"))
	require.NoError(t, os.Symlink("../work2", cwd+"/outside"))
	require.NoError(t, os.Symlink(cwd, base+"/alias"))
	require.NoError(t, os.Link(cwd+"2/a.html", cwd+"/hard.html"))
	require.NoError(t, syscall.Mkfifo(cwd+"/pipe.html", 0600))
	for _, name := range []string{"", ".", "sub", "missing.html", cwd + "2/a.html",
		"a\n.html", "a\u0085.html", "a\\.html", "a\uFFFD.html", "a\xff.html", "a\x00.html",
		"dir/a.html", "dir/../a.html", "missing/../a.html", "link.html", "outside/a.html", "hard.html", "pipe.html", "a.html/.", "a.html/", strings.Repeat("./", 2048) + "a.html"} {
		r, err := Read(cwd, name)
		require.That(t, r == (Result{}) && err == ErrNotFound, name)
	}
	for _, root := range []string{"", ".", base + "/alias", base + "/alias/sub"} {
		_, err := Read(root, "a.html")
		require.That(t, err != nil, root)
	}
}
