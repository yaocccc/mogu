//go:build !noweb

package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

func init() {
	root, err := fs.Sub(assets, "public")
	if err != nil {
		panic(err)
	}
	index, err := assets.ReadFile(dist + "index.html")
	if err != nil {
		panic(err)
	}
	Bundle = sync.OnceValues(buildBundle)
	// Standalone deployments of dist must not probe their host for credentials.
	index = bytes.Replace(index, []byte("<head>"), []byte(`<head><meta name="mogu-hosted">`), 1)
	files := http.FileServerFS(root)
	entries, err := assets.ReadDir(dist + "assets")
	if err != nil {
		panic(err)
	}
	packed := make(map[string]http.HandlerFunc, len(entries))
	for _, entry := range entries {
		url := "/assets/" + strings.TrimSuffix(entry.Name(), ".gz")
		packed[url] = bundleHandler(dist + "assets/" + entry.Name())
	}
	UI = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.Write(index)
			return
		}
		if serve := packed[r.URL.Path]; serve != nil {
			serve(w, r)
			return
		}
		files.ServeHTTP(w, r)
	})
}

func unpack(name string) ([]byte, error) {
	f, err := assets.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	return io.ReadAll(gz)
}

func bundleHandler(name string) http.HandlerFunc {
	// Browsers normally take the direct gzip path. Inflate each fallback
	// at most once, and only if a client actually requests it.
	identity := sync.OnceValues(func() ([]byte, error) { return unpack(name) })
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept-Encoding")
		useGzip, acceptable := negotiateEncoding(r.Header.Values("Accept-Encoding"))
		if !acceptable {
			w.WriteHeader(http.StatusNotAcceptable)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		if useGzip {
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Type", mime.TypeByExtension(path.Ext(r.URL.Path)))
			http.ServeFileFS(w, r, assets, name)
			return
		}
		data, err := identity()
		if err != nil {
			w.Header().Del("Cache-Control")
			http.Error(w, "invalid embedded asset", http.StatusInternalServerError)
			return
		}
		http.ServeContent(w, r, r.URL.Path, time.Time{}, bytes.NewReader(data))
	}
}

// An unspecified identity coding is a fallback unless explicitly excluded
// by *;q=0. An explicit coding takes precedence over the wildcard.
func negotiateEncoding(values []string) (useGzip, acceptable bool) {
	gz, identity, wildcard := -1.0, -1.0, -1.0
	for _, value := range values {
		for item := range strings.SplitSeq(value, ",") {
			coding, params, err := mime.ParseMediaType(strings.TrimSpace(item))
			if err != nil {
				continue
			}
			q := 1.0
			if raw, ok := params["q"]; ok {
				q, err = strconv.ParseFloat(raw, 64)
				if err != nil || !(q >= 0 && q <= 1) {
					q = 0
				}
			}
			switch coding {
			case "gzip", "x-gzip":
				gz = q
			case "identity":
				identity = q
			case "*":
				wildcard = q
			}
		}
	}
	if gz < 0 {
		gz = wildcard
	}
	if gz > 0 && gz >= identity {
		return true, true
	}
	return false, identity > 0 || (identity < 0 && wildcard != 0)
}
