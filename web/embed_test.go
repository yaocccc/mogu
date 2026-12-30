//go:build web && !noweb

package web

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func request(method, path, encoding string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Header.Set("Accept-Encoding", encoding)
	w := httptest.NewRecorder()
	UI.ServeHTTP(w, r)
	return w
}

func TestWebBundle(t *testing.T) {
	b, err := Bundle()
	if err != nil {
		t.Fatal(err)
	}
	if len(b.ID) != 64 || b.Build == "" || b.Bridge != 1 || b.Size != len(b.Data) || b.SHA256 != fmt.Sprintf("%x", sha256.Sum256(b.Data)) {
		t.Fatal("invalid bundle metadata")
	}
	r, err := zip.NewReader(bytes.NewReader(b.Data), int64(b.Size))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"index.html": true, "favicon.svg": true, "THIRD_PARTY_NOTICES.txt": true}
	for _, ext := range []string{"js", "css"} {
		files, _ := filepath.Glob("dist/assets/*." + ext)
		for _, path := range files {
			want[strings.TrimPrefix(path, "dist/")] = true
		}
	}
	for _, f := range r.File {
		if !want[f.Name] {
			t.Fatalf("unexpected or duplicate file %s", f.Name)
		}
		delete(want, f.Name)
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		original, err := os.ReadFile("dist/" + f.Name)
		if err != nil {
			t.Fatal(err)
		}
		if f.Name == "index.html" {
			head := `<head><meta name="mogu-android" content="` + b.ID + `">`
			original = bytes.Replace(original, []byte("<head>"), []byte(head), 1)
			if !bytes.Contains(got, []byte(head)) || bytes.Contains(got, []byte("mogu-hosted")) {
				t.Fatal("wrong Android bootstrap")
			}
		}
		if !bytes.Equal(got, original) {
			t.Fatalf("wrong bytes for %s", f.Name)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing files: %v", want)
	}
}

func TestEmbeddedAssets(t *testing.T) {
	for ext, mime := range map[string]string{"js": "javascript", "css": "text/css"} {
		files, err := filepath.Glob("dist/assets/*." + ext)
		if err != nil || len(files) == 0 {
			t.Fatalf("no built %s files: %v", ext, err)
		}
		for _, file := range files {
			path := "/assets/" + filepath.Base(file)
			for _, tc := range []struct{ accept, coding, suffix string }{
				{"br, gzip, deflate", "gzip", ".gz"},
				{"", "", ""},
			} {
				w := request("GET", path, tc.accept)
				h := w.Header()
				if w.Code != 200 || h.Get("Content-Encoding") != tc.coding || h.Get("Vary") != "Accept-Encoding" ||
					h.Get("Cache-Control") != "public, max-age=31536000, immutable" || !strings.Contains(h.Get("Content-Type"), mime) ||
					h.Get("X-Content-Type-Options") != "nosniff" || h.Get("X-Frame-Options") != "DENY" {
					t.Fatalf("%s (accept %q): %d %v", path, tc.accept, w.Code, h)
				}
				want, err := os.ReadFile(file + tc.suffix)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(w.Body.Bytes(), want) {
					t.Fatalf("%s: response differs from %s", path, file+tc.suffix)
				}
			}
		}
	}
}

func TestEmbeddedCacheScope(t *testing.T) {
	for path, status := range map[string]int{
		"/":                           200,
		"/favicon.svg":                200,
		"/THIRD_PARTY_NOTICES.txt":    200,
		"/assets/missing-12345678.js": 404,
	} {
		w := request("GET", path, "gzip")
		cache := w.Header().Get("Cache-Control")
		if strings.Contains(cache, "immutable") || w.Header().Get("Content-Encoding") != "" {
			t.Fatalf("%s: unexpected headers %v", path, w.Header())
		}
		if path == "/" && (cache != "no-cache" || !strings.Contains(w.Body.String(), `<meta name="mogu-hosted">`)) {
			t.Fatal("hosted page must revalidate and keep its marker")
		}
		if w.Code != status {
			t.Fatalf("%s: status %d", path, w.Code)
		}
	}
}

func builtJS(t *testing.T) string {
	t.Helper()
	files, err := filepath.Glob("dist/assets/*.js")
	if err != nil || len(files) == 0 {
		t.Fatalf("no built JS: %v", err)
	}
	return files[0]
}

func TestEmbeddedRange(t *testing.T) {
	file := builtJS(t)
	path := "/assets/" + filepath.Base(file)
	for coding, suffix := range map[string]string{"identity": "", "gzip": ".gz"} {
		data, err := os.ReadFile(file + suffix)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Accept-Encoding", coding)
		r.Header.Set("Range", "bytes=1-5")
		w := httptest.NewRecorder()
		UI.ServeHTTP(w, r)
		if w.Code != 206 || w.Header().Get("Content-Range") != fmt.Sprintf("bytes 1-5/%d", len(data)) || !bytes.Equal(w.Body.Bytes(), data[1:6]) {
			t.Fatalf("%s range: %d %v", coding, w.Code, w.Header())
		}
	}
	if w := request("GET", path+".gz", "gzip"); w.Code != 404 {
		t.Fatalf("unexpected public gzip URL: %d", w.Code)
	}
}

func TestEmbeddedNegotiation(t *testing.T) {
	path := "/assets/" + filepath.Base(builtJS(t))
	for _, tc := range []struct {
		accept string
		coding string
		status int
	}{
		{"GZip;q=0.7, br", "gzip", 200},
		{"*", "gzip", 200},
		{"gzip;q=0, *;q=1", "", 200},
		{"notgzip, br", "", 200},
		{"gzip;q=0.3, identity;q=1", "", 200},
		{"gzip;q=0, identity;q=0", "", 406},
		{"*;q=0", "", 406},
		{"*;q=0, identity", "", 200},
		{"*;q=0, gzip", "gzip", 200},
	} {
		w := request("HEAD", path, tc.accept)
		if w.Code != tc.status || w.Header().Get("Content-Encoding") != tc.coding || w.Body.Len() != 0 {
			t.Fatalf("%q: %d %v, %d bytes", tc.accept, w.Code, w.Header(), w.Body.Len())
		}
	}
}
