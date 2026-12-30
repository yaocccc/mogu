//go:build !noweb

package web

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/yaocccc/mogu/internal/proto"
)

// Build on the first manual check only. The ZIP contains neither the browser's
// same-origin login marker nor a second, separately built copy of the Web app.
func buildBundle() (proto.WebBundle, error) {
	var b proto.WebBundle
	meta, err := assets.ReadFile(dist + "web-build.json")
	if err != nil {
		return b, err
	}
	if err := json.Unmarshal(meta, &b); err != nil {
		return b, err
	}
	index, err := assets.ReadFile(dist + "index.html")
	if err != nil {
		return b, err
	}
	head := `<head><meta name="mogu-android" content="` + b.ID + `">`
	index = bytes.Replace(index, []byte("<head>"), []byte(head), 1)

	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	count, total := 0, 0
	add := func(name string, content []byte) error {
		count++
		total += len(content)
		if count > 256 || total > 16<<20 {
			return errors.New("Web bundle exceeds extraction limits")
		}
		w, err := z.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write(content)
		return err
	}
	if err := add("index.html", index); err != nil {
		return b, err
	}
	public, err := assets.ReadDir("public")
	if err != nil {
		return b, err
	}
	for _, file := range public {
		data, err := assets.ReadFile("public/" + file.Name())
		if err != nil {
			return b, err
		}
		if err := add(file.Name(), data); err != nil {
			return b, err
		}
	}
	entries, err := assets.ReadDir(dist + "assets")
	if err != nil {
		return b, err
	}
	for _, file := range entries {
		data, err := unpack(dist + "assets/" + file.Name())
		if err != nil {
			return b, err
		}
		if err := add("assets/"+strings.TrimSuffix(file.Name(), ".gz"), data); err != nil {
			return b, err
		}
	}
	if err := z.Close(); err != nil {
		return b, err
	}
	if buf.Len() > 4<<20 {
		return b, errors.New("Web bundle exceeds download limit")
	}
	b.Data = buf.Bytes()
	b.Size = len(b.Data)
	b.SHA256 = fmt.Sprintf("%x", sha256.Sum256(b.Data))
	return b, nil
}
