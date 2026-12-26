package store

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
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
	maxInlineImageBytes  = 8 << 20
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

type mediaRef struct {
	mime string
	rel  string // empty if invalid mime/path
}

type pendingUserMedia struct {
	itemIdx int
	refs    []mediaRef
}

type validatedMedia struct {
	mime string
	rel  string
	info os.FileInfo
}

func extractMediaRefs(convID string, body msg) []mediaRef {
	mediaList := body.subs(9)
	if len(mediaList) == 0 {
		return nil
	}
	refs := make([]mediaRef, len(mediaList))
	for i, m := range mediaList {
		mime := strings.TrimSpace(m.text(1))
		if !allowedImageMIME(mime) {
			continue
		}
		rawPath := cmp.Or(strings.TrimSpace(m.text(5)), strings.TrimSpace(m.text(25)))
		if rel, ok := uploadedMediaRelPath(convID, rawPath); ok {
			refs[i] = mediaRef{mime: mime, rel: rel}
		}
	}
	return refs
}

// convMediaDir caches a single verified os.Root and directory chain check for
// `brain/<convID>/.user_uploaded` across all image reads within one conversation.
type convMediaDir struct {
	rootDir string
	convID  string
	root    *os.Root
	opened  bool
	ok      bool
}

func (d *convMediaDir) close() {
	if d.root != nil {
		_ = d.root.Close()
		d.root = nil
	}
}

func (d *convMediaDir) ensureOpen() bool {
	if d.opened {
		return d.ok
	}
	d.opened = true
	root, err := os.OpenRoot(d.rootDir)
	if err != nil {
		return false
	}
	for _, dir := range []string{
		"brain",
		filepath.Join("brain", d.convID),
		filepath.Join("brain", d.convID, ".user_uploaded"),
	} {
		st, err := root.Lstat(dir)
		if err != nil || !st.IsDir() {
			_ = root.Close()
			return false
		}
	}
	d.root = root
	d.ok = true
	return true
}

// inspect validates ownership, regular-file identity, size bound, and the
// 12-byte raster magic header without reading the full file payload.
func (d *convMediaDir) inspect(ref mediaRef, limit int64) (validatedMedia, bool) {
	if ref.rel == "" || limit <= 0 || !d.ensureOpen() {
		return validatedMedia{}, false
	}
	before, err := d.root.Lstat(ref.rel)
	if err != nil || !before.Mode().IsRegular() || before.Size() <= 0 || before.Size() > limit {
		return validatedMedia{}, false
	}
	if fsutil.RequireOwned(before) != nil {
		return validatedMedia{}, false
	}
	f, err := d.root.Open(ref.rel)
	if err != nil {
		return validatedMedia{}, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !os.SameFile(st, before) || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > limit {
		return validatedMedia{}, false
	}
	var hdr [12]byte
	want := min(int(st.Size()), len(hdr))
	n, err := io.ReadFull(f, hdr[:want])
	if err != nil || sniffImageMIME(hdr[:n]) != ref.mime {
		return validatedMedia{}, false
	}
	return validatedMedia{mime: ref.mime, rel: ref.rel, info: st}, true
}

// read validates ownership, size limit, and magic header and reads the full
// sidecar in a single open/stat/close cycle (used by direct non-deferred callers).
func (d *convMediaDir) read(ref mediaRef, limit int64) (session.Image, int64, bool) {
	if ref.rel == "" || limit <= 0 || !d.ensureOpen() {
		return session.Image{}, 0, false
	}
	before, err := d.root.Lstat(ref.rel)
	if err != nil || !before.Mode().IsRegular() || before.Size() <= 0 || before.Size() > limit {
		return session.Image{}, 0, false
	}
	if fsutil.RequireOwned(before) != nil {
		return session.Image{}, 0, false
	}
	f, err := d.root.Open(ref.rel)
	if err != nil {
		return session.Image{}, 0, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !os.SameFile(st, before) || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > limit {
		return session.Image{}, 0, false
	}
	raw := make([]byte, st.Size())
	if _, err := io.ReadFull(f, raw); err != nil {
		return session.Image{}, 0, false
	}
	var tail [1]byte
	if n, err := f.Read(tail[:]); n != 0 || !errors.Is(err, io.EOF) {
		return session.Image{}, 0, false
	}
	if sniffImageMIME(raw) != ref.mime {
		return session.Image{}, 0, false
	}
	return session.Image{
		MimeType: ref.mime,
		Data:     base64.StdEncoding.EncodeToString(raw),
	}, st.Size(), true
}

func (d *convMediaDir) readValidated(m validatedMedia) (session.Image, bool) {
	if !d.ensureOpen() {
		return session.Image{}, false
	}
	before, err := d.root.Lstat(m.rel)
	if err != nil || !sameFileVersion(before, m.info) || fsutil.RequireOwned(before) != nil {
		return session.Image{}, false
	}
	f, err := d.root.Open(m.rel)
	if err != nil {
		return session.Image{}, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !sameFileVersion(st, m.info) {
		return session.Image{}, false
	}
	raw := make([]byte, st.Size())
	if _, err := io.ReadFull(f, raw); err != nil {
		return session.Image{}, false
	}
	// Confirm no extra bytes were appended concurrently.
	var tail [1]byte
	if n, err := f.Read(tail[:]); n != 0 || !errors.Is(err, io.EOF) {
		return session.Image{}, false
	}
	if sniffImageMIME(raw) != m.mime {
		return session.Image{}, false
	}
	return session.Image{
		MimeType: m.mime,
		Data:     base64.StdEncoding.EncodeToString(raw),
	}, true
}

// imagesJSONExtraBytes returns the exact byte delta added to json.Marshal(item)
// when item.Images (previously nil) is populated with validated images.
// All allowed raster MIME strings and base64.StdEncoding characters are
// JSON-safe without escaping.
func imagesJSONExtraBytes(media []validatedMedia) int {
	if len(media) == 0 {
		return 0
	}
	// ,"images":[ ... ] -> 12 bytes + (len-1) commas.
	total := 12 + (len(media) - 1)
	for _, m := range media {
		// {"data":"<b64>","mimeType":"<mime>"} -> 25 + b64Len + len(mime).
		total += 25 + base64.StdEncoding.EncodedLen(int(m.info.Size())) + len(m.mime)
	}
	return total
}

func appendUnavailableMarkers(it *session.Item, count int) {
	if count <= 0 {
		return
	}
	var b strings.Builder
	b.Grow(len(it.Text) + count*len("\n[image unavailable]"))
	b.WriteString(it.Text)
	for range count {
		if b.Len() == 0 {
			b.WriteString("[image unavailable]")
		} else {
			b.WriteString("\n[image unavailable]")
		}
	}
	it.Text = b.String()
}

func (s *Store) deferredImageLoader(convID string, media []validatedMedia) func(context.Context, session.Item) (session.Item, error) {
	return func(ctx context.Context, base session.Item) (session.Item, error) {
		if err := ctx.Err(); err != nil {
			return session.Item{}, err
		}
		if err := s.scope.Verify(); err != nil {
			return session.Item{}, err
		}
		dir := convMediaDir{rootDir: s.scope.Root(), convID: convID}
		defer dir.close()

		images := make([]session.Image, len(media))
		for i, m := range media {
			if err := ctx.Err(); err != nil {
				return session.Item{}, err
			}
			im, ok := dir.readValidated(m)
			if !ok {
				return session.Item{}, driver.ErrHistory
			}
			images[i] = im
		}
		base.Images = images
		return base, nil
	}
}

// resolveUserMedia resolves media attachments for user items within the projected
// span in newest-first order so recent images are never starved by old ones.
// When deferThreshold > 0, items whose encoded size exceeds deferThreshold (or
// the inline thumbnail cap) are validated by stat + 12-byte header only and
// returned as on-demand DeferredItems.
func (s *Store) historyImageBudget() int {
	if s != nil && s.maxHistoryImageBytes > 0 {
		return s.maxHistoryImageBytes
	}
	return maxHistoryImageBytes
}

func (s *Store) resolveUserMedia(ctx context.Context, convID string, pending []pendingUserMedia, items []session.Item, deferThreshold int) map[string]session.DeferredItem {
	if s == nil || len(pending) == 0 {
		return nil
	}
	historyBudget := s.historyImageBudget()
	dir := convMediaDir{rootDir: s.scope.Root(), convID: convID}
	defer dir.close()

	var deferred map[string]session.DeferredItem
	budgetUsed := 0
	for i := len(pending) - 1; i >= 0; i-- {
		if ctx.Err() != nil {
			break
		}
		pm := pending[i]
		it := &items[pm.itemIdx]

		if deferThreshold == 0 {
			// Direct (non-deferred) caller: read in one open per image within
			// the newest-first global budget.
			var images []session.Image
			unavailable := 0
			for _, ref := range pm.refs {
				limit := min(int64(maxRawImageBytes), int64(historyBudget-budgetUsed))
				if im, sz, ok := dir.read(ref, limit); ok {
					images = append(images, im)
					budgetUsed += int(sz)
				} else {
					unavailable++
				}
			}
			it.Images = images
			appendUnavailableMarkers(it, unavailable)
			continue
		}

		var valid []validatedMedia
		var itemRaw int64
		unavailable := 0
		for _, ref := range pm.refs {
			limit := min(int64(maxRawImageBytes), int64(historyBudget)-itemRaw)
			if m, ok := dir.inspect(ref, limit); ok {
				valid = append(valid, m)
				itemRaw += m.info.Size()
			} else {
				unavailable++
			}
		}

		if len(valid) == 0 {
			appendUnavailableMarkers(it, unavailable)
			continue
		}

		appendUnavailableMarkers(it, unavailable)
		extra := imagesJSONExtraBytes(valid)
		shouldInline := extra <= deferThreshold && budgetUsed+int(itemRaw) <= maxInlineImageBytes
		if shouldInline {
			if baseJSON, err := json.Marshal(*it); err != nil || len(baseJSON)+extra > deferThreshold {
				shouldInline = false
			}
		}
		if !shouldInline {
			if deferred == nil {
				deferred = make(map[string]session.DeferredItem)
			}
			deferred[it.ID] = session.DeferredItem{
				ExtraBytes: extra,
				Load:       s.deferredImageLoader(convID, valid),
			}
			continue
		}
		var images []session.Image
		lateUnavailable := 0
		for _, m := range valid {
			if im, ok := dir.readValidated(m); ok {
				images = append(images, im)
				budgetUsed += int(m.info.Size())
			} else {
				lateUnavailable++
			}
		}
		it.Images = images
		appendUnavailableMarkers(it, lateUnavailable)
	}
	return deferred
}
