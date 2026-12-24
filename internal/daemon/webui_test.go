package daemon

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestNewWebHandler(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(secret, []byte("TOP-SECRET"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "assets"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><title>Mogu</title>"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "assets", "app.js"), []byte("console.log(1)"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("SECRET=1"), 0o600))
	require.NoError(t, os.Symlink(secret, filepath.Join(dir, "escape.txt")))

	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()
	h := NewWebHandler(root.FS())

	get := func(method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, "http://127.0.0.1:8765"+path, nil))
		return rec
	}

	r := get(http.MethodGet, "/")
	require.Thatf(t, r.Code == http.StatusOK && strings.Contains(r.Body.String(), "<title>Mogu</title>"), "GET /: %d %q", r.Code, r.Body.String())
	require.That(t, r.Header().Get("X-Content-Type-Options") == "nosniff", "nosniff")
	require.That(t, r.Header().Get("Referrer-Policy") == "no-referrer", "referrer")
	require.That(t, r.Header().Get("X-Frame-Options") == "DENY", "xfo")
	require.That(t, r.Header().Get("Cache-Control") == "no-cache", "index cache")

	require.That(t, get(http.MethodHead, "/").Code == http.StatusOK, "HEAD /")
	a := get(http.MethodGet, "/assets/app.js")
	require.Thatf(t, a.Code == http.StatusOK && strings.Contains(a.Header().Get("Cache-Control"), "immutable"), "asset: %d %q", a.Code, a.Header().Get("Cache-Control"))
	require.That(t, get(http.MethodPost, "/").Code == http.StatusMethodNotAllowed, "POST /")

	for _, denied := range []string{"/.env", "/assets/", "/escape.txt", "/pairing/open", "/../secret.txt", "/missing"} {
		rec := get(http.MethodGet, denied)
		require.Thatf(t, rec.Code == http.StatusNotFound && !strings.Contains(rec.Body.String(), "TOP-SECRET"), "%s: %d %q", denied, rec.Code, rec.Body.String())
	}
}
