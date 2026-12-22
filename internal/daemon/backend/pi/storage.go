package pi

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	pisession "github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// The discriminator pairs a persistent inode identity with its relative locator.
// A re-used header UUID and filename alone cannot authenticate a replacement.
func (d *Driver) key(rel, id string, st os.FileInfo) (driver.NativeKey, error) {
	tag, err := fileIdentity(st)
	if err != nil {
		return driver.NativeKey{}, err
	}
	return driver.NativeKey{Kind: "pi", Namespace: d.root, ID: id, Discriminator: tag + ":" + rel}, nil
}
func (d *Driver) matches(k driver.NativeKey, rel, id string, st os.FileInfo) bool {
	actual, err := d.key(rel, id, st)
	return err == nil && actual == k
}
func validRelative(rel string) bool {
	return filepath.IsLocal(rel) && filepath.Clean(rel) == rel && filepath.Ext(rel) == ".jsonl"
}

// FileKey builds a candidate for a file alias. ProbeMetadata must still
// authenticate the file and its header before resolving the key.
func (d *Driver) FileKey(rel, id string, st os.FileInfo) (driver.NativeKey, error) {
	if !validRelative(rel) || id == "" || st == nil {
		return driver.NativeKey{}, driver.ErrHistory
	}
	return d.key(rel, id, st)
}

// RelativeFile returns an empty path for an invalid or foreign locator.
func (d *Driver) RelativeFile(k driver.NativeKey) string {
	_, rel, _ := d.locator(k)
	return rel
}

// MatchesFile checks the selected inode, not the current contents or header.
func (d *Driver) MatchesFile(k driver.NativeKey, st os.FileInfo) bool {
	_, rel, err := d.locator(k)
	return err == nil && st != nil && d.matches(k, rel, k.ID, st)
}

// InodeTag identifies a candidate Pi file for a new lease. Empty means
// that the filesystem cannot prove its identity.
func InodeTag(st os.FileInfo) string {
	tag, _ := fileIdentity(st)
	return tag
}

// SplitLocator checks the relative path. A writer must separately verify
// the returned inode tag and the session's header and namespace.
func SplitLocator(k driver.NativeKey) (tag, rel string, valid bool) {
	tag, rel, ok := strings.Cut(k.Discriminator, ":")
	return tag, rel, ok && validRelative(rel)
}

func (d *Driver) locator(k driver.NativeKey) (string, string, error) {
	tag, rel, ok := SplitLocator(k)
	if k.Kind != "pi" || k.Namespace != d.root || k.ID == "" || !ok || tag == "" {
		return "", "", driver.ErrHistory
	}
	return tag, rel, nil
}
func missing(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return errors.Join(driver.ErrNotFound, err)
	}
	return err
}

// Check the entire path, including sessions/. Do not follow an archive link
// back into the store or allow read-only requests to escape the namespace.
func (d *Driver) check(rel string, missingOK bool) error {
	if !validRelative(rel) {
		return driver.ErrHistory
	}
	path := filepath.Join(d.root, rel)
	for p := path; ; p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		switch {
		case errors.Is(err, fs.ErrNotExist) && missingOK:
		case err != nil:
			return missing(err)
		case p == path && !st.Mode().IsRegular(), p != path && !st.IsDir():
			return driver.ErrHistory
		}
		if p == d.cfg.AgentDir {
			break
		}
	}
	return nil
}
func (d *Driver) openFile(rel string) (*os.File, os.FileInfo, error) {
	if err := d.check(rel, false); err != nil {
		return nil, nil, err
	}
	path := filepath.Join(d.root, rel)
	before, err := os.Lstat(path)
	if err != nil {
		return nil, nil, missing(err)
	}
	// Rooted open confines every component even if renamed during pathname
	// traversal. Lstat and descriptor identity also reject substituted inodes.
	root, err := os.OpenRoot(d.cfg.AgentDir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	f, err := root.Open(filepath.Join("sessions", rel))
	if err != nil {
		return nil, nil, missing(err)
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(before, st) {
		f.Close()
		return nil, nil, errors.Join(driver.ErrHistory, err)
	}
	return f, st, nil
}
func header(r *bufio.Reader) (pisession.Header, error) {
	var h pisession.Header
	// Most headers fit in the small discovery buffer. Only allocate a
	// larger record when needed; never spill into the message body.
	var prefix []byte
	line, err := r.ReadSlice('\n')
	for errors.Is(err, bufio.ErrBufferFull) && len(prefix)+len(line) < 64<<10 {
		prefix = append(prefix, line...)
		line, err = r.ReadSlice('\n')
	}
	if prefix != nil {
		line = append(prefix, line...)
	}
	if len(line) > 64<<10 || (err != nil && !errors.Is(err, io.EOF)) {
		// Discovery can still distinguish a foreign stream if its type
		// appeared beyond the first buffer. Never accept a truncated header.
		if errors.Is(err, bufio.ErrBufferFull) {
			h.Type = prefixRecordType(line)
		}
		return h, errors.Join(driver.ErrHistory, err)
	}
	if e := json.Unmarshal(line, &h); e != nil {
		if errors.Is(err, io.EOF) && len(line) < 64<<10 {
			return h, errors.Join(driver.ErrHistory, io.ErrUnexpectedEOF)
		}
		return h, driver.ErrHistory
	}
	if h.Type != "session" || h.ID == "" {
		return h, driver.ErrHistory
	}
	return h, nil
}
func (d *Driver) inspect(rel string) (pisession.Header, os.FileInfo, error) {
	f, info, err := d.openFile(rel)
	if err != nil {
		return pisession.Header{}, nil, err
	}
	defer f.Close()
	h, err := header(bufio.NewReaderSize(f, 512))
	return h, info, err
}

const pageSize = 200

type message struct {
	Role, ParentToolCallID string
	Content                json.RawMessage
}

// AssistantText extracts only text blocks from a live assistant message_end.
func AssistantText(raw json.RawMessage) string {
	var e struct {
		ParentToolCallID string
		Message          message
	}
	if json.Unmarshal(raw, &e) != nil || e.ParentToolCallID != "" || e.Message.Role != "assistant" {
		return ""
	}
	return visible(e.Message)
}

// Only native user / assistant text is returned to generic consumers. Other
// records still authenticate the chain but never become handoff plaintext.
func visible(m message) string {
	if m.ParentToolCallID != "" || m.Role != "user" && m.Role != "assistant" {
		return ""
	}
	if len(m.Content) == 0 || m.Content[0] != '[' {
		var s string
		if json.Unmarshal(m.Content, &s) == nil {
			return s
		}
	}
	var parts []struct{ Type, Text string }
	if json.Unmarshal(m.Content, &parts) != nil {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}
func (d *Driver) ReadHistory(ctx context.Context, k driver.NativeKey, span driver.Span) (driver.History, error) {
	return d.readHistory(ctx, k, span, nil)
}

func (d *Driver) readHistory(ctx context.Context, k driver.NativeKey, span driver.Span, liveChain map[string][sha256.Size]byte) (driver.History, error) {
	rows, err := d.readSpans(ctx, k, []driver.Span{span}, liveChain, false, session.SnapshotPreparation{})
	if err != nil {
		return driver.History{}, err
	}
	return rows[0].History, nil
}
func (d *Driver) ReadSpans(ctx context.Context, k driver.NativeKey, spans []driver.Span) ([]driver.History, error) {
	return session.Histories(d.readSpans(ctx, k, spans, nil, false, session.SnapshotPreparation{}))
}

// ReadProjectedSpans returns rich historical Pi blocks and bounded visible text
// from the same authenticated descriptor. No process or lock is acquired.
func (d *Driver) ReadProjectedSpans(ctx context.Context, k driver.NativeKey, spans []driver.Span, p session.SnapshotPreparation) ([]session.ProjectedSpan, error) {
	return d.readSpans(ctx, k, spans, nil, true, p)
}

func (d *Driver) readSpans(ctx context.Context, k driver.NativeKey, spans []driver.Span, live map[string][sha256.Size]byte, rich bool, p session.SnapshotPreparation) ([]session.ProjectedSpan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(spans) == 0 {
		return nil, nil
	}
	_, rel, err := d.locator(k)
	if err != nil {
		return nil, err
	}
	f, info, err := d.openFile(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	h, err := header(r)
	if err != nil {
		return nil, err
	}
	if !d.matches(k, rel, h.ID, info) {
		return nil, driver.ErrHistory
	}
	var verify func(string, []byte) error
	var preview assistantModels
	if live != nil {
		verify = func(id string, raw []byte) error {
			if want, ok := live[id]; ok {
				got, err := entryDigest(raw)
				if err != nil || got != want {
					return driver.ErrHistory
				}
			}
			return nil
		}
	} else if rich && len(spans) == 1 && spans[0] == (driver.Span{}) {
		preview = make(assistantModels)
		verify = preview.capture
	}
	rows, err := (pisession.SnapshotPreparation{Request: p}).PrepareSpans(ctx, h, filepath.Join(d.root, rel), r, spans, pisession.SpanOptions{Rich: rich, Verify: verify})
	if err != nil {
		return nil, err
	}
	// Only a whole-owner projection has a verified route prefix. Timeline
	// segments, handoff records and live reads must not inherit local hints.
	if preview != nil && rows[0].Err == nil && rows[0].RoutePrefix() != nil {
		preview.apply(&rows[0], ReadPreviewConfig(d.cfg.AgentDir, h.Cwd))
	}
	if err = d.check(rel, false); err != nil {
		return nil, err
	}
	now, err := os.Lstat(filepath.Join(d.root, rel))
	if err != nil {
		return nil, missing(err)
	}
	if !session.SameFileVersion(info, now) {
		return nil, driver.ErrHistory
	}
	return rows, nil
}
