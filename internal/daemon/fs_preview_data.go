//go:build unix

package daemon

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/proto"
	_ "golang.org/x/image/webp"
)

var previewMIME = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp",
	".html": "text/html", ".htm": "text/html", ".svg": "image/svg+xml",
}

func previewUnavailable(reason string) error {
	return &proto.Error{Code: proto.CodeUnavailable, Reason: reason, Message: "file preview unavailable"}
}

func readFilePreview(cwd, name string) (proto.FSPreviewResult, error) {
	var result proto.FSPreviewResult
	target := previewPath(cwd, name)
	path, err := filepath.Rel(cwd, target)
	if err != nil || target == "" {
		return result, previewNotFound()
	}
	f, size := openPreview(target)
	if f == nil {
		return result, previewNotFound()
	}
	defer f.Close()

	mime := previewMIME[strings.ToLower(filepath.Ext(path))]
	if mime == "" {
		return result, previewUnavailable("unsupported")
	}
	limit := int64(8 << 20)
	if mime == "text/html" || mime == "image/svg+xml" {
		limit = 1 << 20
	}
	if size > limit {
		return result, previewUnavailable("too_large")
	}
	if size <= 0 {
		return result, previewUnavailable("unsupported")
	}
	// One allocation, bounded even if the file grows. Reject short reads
	// and never return the prefix of a file that exceeded the limit.
	data := make([]byte, size+1)
	n, err := io.ReadFull(f, data)
	if int64(n) > limit {
		return result, previewUnavailable("too_large")
	}
	if err != io.ErrUnexpectedEOF || int64(n) != size {
		return result, previewNotFound()
	}
	data = data[:n]
	if !validPreview(mime, data) {
		return result, previewUnavailable("unsupported")
	}
	return proto.FSPreviewResult{Path: path, MIMEType: mime, Data: base64.StdEncoding.EncodeToString(data)}, nil
}

func validPreview(mime string, data []byte) bool {
	if mime == "text/html" || mime == "image/svg+xml" {
		if !utf8.Valid(data) {
			return false
		}
		for _, b := range data {
			if b < 0x20 && b != '\t' && b != '\n' && b != '\r' && b != '\f' {
				return false
			}
		}
		src := bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\uFEFF")))
		if mime == "image/svg+xml" {
			return svgRoot(src)
		}
		// Do not accept arbitrary XML or renamed text. A leading comment
		// alone can match the HTML sniffer even in an SVG document.
		if strings.HasPrefix(http.DetectContentType(src), "text/html;") {
			return !svgRoot(src)
		}
		return previewHTMLOpening(src)
	}
	if http.DetectContentType(data) != mime {
		return false
	}
	// Bound image dimensions before encoding; never decompress the raster here.
	const maxSide, maxPixels = 16 << 10, 16 << 20
	c, _, err := image.DecodeConfig(bytes.NewReader(data))
	return err == nil && c.Width > 0 && c.Height > 0 && c.Width <= maxSide && c.Height <= maxSide && c.Width*c.Height <= maxPixels
}

// Supplement net/http's short HTML signature list within the same sniff window.
func previewHTMLOpening(src []byte) bool {
	if len(src) == 0 || src[0] != '<' {
		return false
	}
	tag := src[1:min(len(src), 512)]
	end := bytes.IndexAny(tag, "<>")
	if end < 0 || tag[end] != '>' {
		return false
	}
	name := bytes.TrimSuffix(tag[:end], []byte("/"))
	if i := bytes.IndexAny(name, " \t\n\r\f"); i >= 0 {
		name = name[:i]
	}
	switch strings.ToLower(string(name)) {
	case "meta", "link", "style", "main", "section", "article", "header", "footer", "nav", "aside",
		"h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "figure", "form":
		return true
	}
	return false
}

// Only inspect the document element. The source remains untrusted; never
// expand external entities, fetch related resources or render on the daemon.
func svgRoot(src []byte) bool {
	d := xml.NewDecoder(bytes.NewReader(src))
	for {
		token, err := d.Token()
		if err != nil {
			return false
		}
		switch v := token.(type) {
		case xml.StartElement:
			return v.Name.Local == "svg" && (v.Name.Space == "" || v.Name.Space == "http://www.w3.org/2000/svg")
		case xml.CharData:
			if len(bytes.TrimSpace(v)) != 0 {
				return false
			}
		}
	}
}
