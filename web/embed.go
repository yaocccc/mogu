//go:build web

package web

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
)

//go:embed dist
var assets embed.FS

func init() {
	root, err := fs.Sub(assets, "dist")
	if err != nil {
		panic(err)
	}
	index, err := fs.ReadFile(root, "index.html")
	if err != nil {
		panic(err)
	}
	// Standalone deployments of dist must not probe their host for credentials.
	index = bytes.Replace(index, []byte("<head>"), []byte(`<head><meta name="mogu-hosted">`), 1)
	files := http.FileServerFS(root)
	UI = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.Write(index)
			return
		}
		files.ServeHTTP(w, r)
	})
}
