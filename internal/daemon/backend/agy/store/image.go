package store

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

const (
	maxEncodedImageBytes = 16 << 20
	maxRawImageBytes     = 12 << 20
	maxHistoryImageBytes = 64 << 20
)

func allowedImageMIME(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

func sniffImageMIME(b []byte) string {
	switch {
	case len(b) >= 8 && bytes.Equal(b[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png"
	case len(b) >= 3 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff:
		return "image/jpeg"
	case len(b) >= 6 && (bytes.Equal(b[:6], []byte("GIF87a")) || bytes.Equal(b[:6], []byte("GIF89a"))):
		return "image/gif"
	case len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		return "image/webp"
	default:
		return ""
	}
}

// ValidEncodedImage validates the raster MIME allowlist, strict canonical
// base64 encoding, size limit, and magic header bytes without allocating a
// full decoded image buffer.
func ValidEncodedImage(mime, data string) bool {
	if !allowedImageMIME(mime) || data == "" || len(data) > maxEncodedImageBytes {
		return false
	}
	enc := base64.StdEncoding.Strict()
	if !driver.ValidImageData(data, enc) {
		return false
	}
	prefix := data
	if len(prefix) > 16 {
		prefix = prefix[:16]
	}
	var hdr [12]byte
	n, err := enc.Decode(hdr[:], []byte(prefix))
	return err == nil && sniffImageMIME(hdr[:n]) == mime
}

// uploadedMediaRelPath extracts a root-relative sidecar path strictly scoped
// to `brain/<convID>/.user_uploaded/<file>` from an absolute native media path.
func uploadedMediaRelPath(convID, rawPath string) (string, bool) {
	rawPath = strings.TrimSpace(rawPath)
	if !ValidID(convID) || !strings.HasPrefix(rawPath, "/") ||
		strings.ContainsAny(rawPath, "\\\x00") || !utf8.ValidString(rawPath) {
		return "", false
	}
	parts := strings.Split(rawPath, "/")
	n := len(parts)
	if n < 5 || slices.Contains(parts[1:], "") || slices.Contains(parts[1:], ".") || slices.Contains(parts[1:], "..") {
		return "", false
	}
	base := parts[n-1]
	if parts[n-4] != "brain" || parts[n-3] != convID || parts[n-2] != ".user_uploaded" || len(base) > 255 {
		return "", false
	}
	return filepath.Join("brain", convID, ".user_uploaded", base), true
}

func (s *Store) readUploadedImage(convID string, media msg, usedBytes *int) (session.Image, bool) {
	if s == nil {
		return session.Image{}, false
	}
	mime := strings.TrimSpace(media.text(1))
	if !allowedImageMIME(mime) {
		return session.Image{}, false
	}
	rawPath := cmp.Or(strings.TrimSpace(media.text(5)), strings.TrimSpace(media.text(25)))
	rel, ok := uploadedMediaRelPath(convID, rawPath)
	if !ok {
		return session.Image{}, false
	}

	limit := int64(maxRawImageBytes)
	if usedBytes != nil {
		rem := maxHistoryImageBytes - *usedBytes
		if rem <= 0 {
			return session.Image{}, false
		}
		limit = min(limit, int64(rem))
	}

	raw, _, err := fsutil.ReadRootFile(s.scope.Root(), rel, limit, fsutil.RequireOwned)
	if err != nil || len(raw) == 0 || sniffImageMIME(raw) != mime {
		return session.Image{}, false
	}
	if usedBytes != nil {
		*usedBytes += len(raw)
	}
	return session.Image{
		MimeType: mime,
		Data:     base64.StdEncoding.EncodeToString(raw),
	}, true
}
