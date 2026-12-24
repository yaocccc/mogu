package session

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	scan "github.com/yaocccc/mogu/internal/daemon/backend/activity"
	shared "github.com/yaocccc/mogu/internal/daemon/session"
)

// ReadForkSource binds the cold fork's history to the inode and session ID
// selected by the handle. Check the open descriptor, not a prior path lookup.
func ReadForkSource(path, id string, selected os.FileInfo) (json.RawMessage, error) {
	if id == "" || selected == nil {
		return nil, errors.New("missing fork source identity")
	}
	_, entries, err := readPreview(path, id, selected)
	return entries, err
}

// readPreview reads a saved header and entries from one stable descriptor: a
// read-only display snapshot, never an authority for sending.
func readPreview(path, id string, selected os.FileInfo) (Header, json.RawMessage, error) {
	header, f, r, opened, err := openPreview(path)
	if err != nil {
		return header, nil, err
	}
	defer f.Close()
	if selected != nil && (header.ID != id || !os.SameFile(selected, opened) || opened.Size() < selected.Size()) {
		return header, nil, errors.New("fork source changed before reading")
	}
	entries, err := readEntries(r, path)
	if err != nil {
		return header, nil, err
	}
	if err := checkSessionFileVersion(path, opened); err != nil {
		return header, nil, err
	}
	return header, entries, nil
}

// openPreview returns a reader immediately after the validated header. Both
// preview APIs use the same descriptor/identity checks; neither follows a
// symlink at the requested path nor accepts a replacement during the read.
func openPreview(path string) (Header, *os.File, *bufio.Reader, os.FileInfo, error) {
	var header Header
	before, err := os.Lstat(path)
	if err != nil {
		return header, nil, nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return header, nil, nil, nil, fmt.Errorf("history is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return header, nil, nil, nil, err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
		}
	}()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return header, nil, nil, nil, fmt.Errorf("history changed before reading")
	}
	r := bufio.NewReaderSize(f, 64*1024)
	raw, err := readRecord(r)
	if err != nil && !errors.Is(err, io.EOF) {
		return header, nil, nil, nil, err
	}
	if err := json.Unmarshal(raw, &header); err != nil || header.Type != "session" || header.ID == "" {
		return Header{}, nil, nil, nil, fmt.Errorf("history has no valid session header")
	}
	normalizeOrigin(&header)
	ok = true
	return header, f, r, opened, nil
}

func checkSessionFileVersion(path string, opened os.FileInfo) error {
	after, err := os.Lstat(path)
	if err != nil || !after.Mode().IsRegular() || !shared.SameFileVersion(opened, after) {
		return fmt.Errorf("history changed while reading")
	}
	return nil
}

type previewHistory struct {
	entries    []entry
	leaf       string
	incomplete bool
}

// Scan native history once, retaining raw message and metadata fields for
// the same branch/projection logic as get_entries.
func readPreviewHistory(path string) (Header, previewHistory, error) {
	header, f, r, opened, err := openPreview(path)
	if err != nil {
		return header, previewHistory{}, err
	}
	defer f.Close()
	history := previewHistory{entries: make([]entry, 0, min(max(int(opened.Size()/512), 16), 8192))}
	var e entry
	var budget contextBudget
	history.incomplete, err = readHistory(r, path, func(raw []byte) error {
		e = entry{} // Reuse the decode target, never a previous entry's fields.
		parseErr := json.Unmarshal(raw, &e)
		if e.Type == "session" {
			return errExtraHeader
		}
		if parseErr != nil {
			return parseErr
		}
		budget.capture(&e, raw)
		history.entries = append(history.entries, e)
		history.leaf = cmp.Or(e.ID, history.leaf)
		return nil
	})
	if err == nil {
		err = checkSessionFileVersion(path, opened)
	}
	if err != nil {
		return header, previewHistory{}, err
	}
	return header, history, nil
}

// readEntries returns get_entries-compatible JSON for the records after an
// already validated header. Like pi on reopening a JSONL file, its leaf is the
// last persisted entry (navigation alone is not persisted).
func readEntries(r *bufio.Reader, path string) (json.RawMessage, error) {
	entries := []json.RawMessage{}
	var leaf *string
	incomplete, err := readHistory(r, path, func(raw []byte) error {
		var e struct{ Type, ID string }
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		if e.Type == "session" {
			return errExtraHeader
		}
		entries = append(entries, bytes.Clone(raw))
		if e.ID != "" {
			leaf = new(e.ID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		Entries    []json.RawMessage `json:"entries"`
		LeafID     *string           `json:"leafId"`
		Incomplete bool              `json:"moguIncomplete,omitempty"`
	}{entries, leaf, incomplete})
}

var errExtraHeader = errors.New("unexpected session header")

// Stop at the first identity boundary or unfinished final record. The saved
// prefix is still displayable, but cannot establish the current declarations.
func readHistory(r *bufio.Reader, path string, visit func([]byte) error) (incomplete bool, readErr error) {
	var raw []byte
	var err error
	for line := 2; ; line++ { // Line 1 is the validated header.
		raw, err = readLine(r, raw[:0], recordLimit, false)
		if len(bytes.TrimSpace(raw)) > 0 {
			if parseErr := visit(raw); parseErr != nil {
				if parseErr == errExtraHeader || (errors.Is(err, io.EOF) && strings.Contains(parseErr.Error(), "unexpected end")) {
					return true, nil
				}
				return false, fmt.Errorf("%s:%d: %w", path, line, parseErr)
			}
		}
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
}

func readRecord(r *bufio.Reader) ([]byte, error) {
	return readLine(r, nil, recordLimit, false)
}

const recordLimit = 256 << 20

var scanRecordLimit = 64 << 20

// readScanRecord serves cross-session scans (listing, activity). One oversized
// record must not hide every other session: it is consumed through its newline
// and returned empty, which no scan can decode, so the scan resumes at the next
// record. Loading or mutating a single session keeps the strict reader above.
func readScanRecord(r *bufio.Reader, out []byte) ([]byte, error) {
	return readLine(r, out, scanRecordLimit, true)
}

// JSON decoders copy retained raw messages so the caller can reuse out.
// The LF delimiter is not part of the record or its byte budget.
func readLine(r *bufio.Reader, out []byte, limit int, skipOversized bool) ([]byte, error) {
	return scan.ReadLine(r, out, limit, skipOversized)
}

// List reads native session metadata without changing sessions or following
// symlinked directories/files. Missing session directories are normal.
func List(root, cwd string) ([]Summary, error) {
	return listSessions(filepath.Join(root, "sessions"), cwd)
}

// walkSessionFiles opens regular session logs for an in-place read.
// The visitor is responsible for the post-read identity check.
func walkSessionFiles(dir string, visit func(string, *os.File, os.FileInfo) error) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if path == dir && errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 || filepath.Ext(path) != ".jsonl" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return scan.VisitRegular(
			func() (*os.File, error) { return os.Open(path) },
			info,
			nil,
			"session file "+path,
			func(f *os.File, opened os.FileInfo) error { return visit(path, f, opened) },
		)
	})
}

// Reject path replacement, but allow the active writer to append.
func checkSessionFileIdentity(path string, opened os.FileInfo) error {
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !current.Mode().IsRegular() || !os.SameFile(opened, current) {
		return fmt.Errorf("session file changed while reading: %s", path)
	}
	return nil
}

func listSessions(dir, cwd string) ([]Summary, error) {
	var result []Summary
	if cwd != "" {
		abs, err := filepath.Abs(cwd)
		if err != nil {
			return nil, err
		}
		cwd = filepath.Clean(abs)
	}
	err := walkSessionFiles(dir, func(path string, f *os.File, opened os.FileInfo) error {
		v, err := readSessionSummary(f, path, cwd, opened)
		if err != nil || v.Path == "" {
			return err
		}
		if err := checkSessionFileIdentity(path, opened); err != nil {
			return err
		}
		result = append(result, v)
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(result, func(a, b Summary) int {
		return cmp.Or(cmp.Compare(b.Modified, a.Modified), strings.Compare(a.Path, b.Path))
	})
	return result, nil
}

// ReadFileSummary scans one already opened native file, not its directory.
func ReadFileSummary(f *os.File, path, cwd string, opened os.FileInfo) (Summary, error) {
	v, e := readSessionSummary(f, path, cwd, opened)
	if e == nil {
		e = checkSessionFileVersion(path, opened)
	}
	return v, e
}

// borrowJSON aliases the caller's reusable line buffer for the duration of one
// decode step without copying large message/content payloads.
type borrowJSON []byte

func (b *borrowJSON) UnmarshalJSON(raw []byte) error { *b = raw; return nil }

func readSessionSummary(f io.Reader, path, cwd string, opened os.FileInfo) (Summary, error) {
	r := bufio.NewReaderSize(f, 32*1024)
	raw, err := readScanRecord(r, nil)
	if err != nil && !errors.Is(err, io.EOF) {
		return Summary{}, err
	}
	var header Header
	if json.Unmarshal(raw, &header) != nil || header.Type != "session" {
		return Summary{}, nil
	}
	if cwd != "" && filepath.Clean(header.Cwd) != cwd {
		return Summary{}, nil
	}
	normalizeOrigin(&header)
	v := Summary{ID: header.ID, Path: path, Cwd: header.Cwd, Modified: opened.ModTime().UnixMilli(), ParentSession: header.ParentSession, Fork: header.Fork}
	for !errors.Is(err, io.EOF) {
		raw, err = readScanRecord(r, raw[:0])
		if err != nil && !errors.Is(err, io.EOF) {
			return Summary{}, err
		}
		// After the first user message, only a rename or another session
		// header matters. Decode a minimal struct without copying Message.
		if v.FirstMessage != "" {
			if !bytes.Contains(raw, []byte(`"session`)) && !bytes.Contains(raw, []byte(`\u`)) {
				continue
			}
			var e struct{ Type, Name string }
			parseErr := json.Unmarshal(raw, &e)
			if e.Type == "session" {
				break
			}
			if parseErr == nil && e.Type == "session_info" {
				v.Name = e.Name
			}
			continue
		}
		var e struct {
			Type             string     `json:"type"`
			Name             string     `json:"name"`
			ParentToolCallID string     `json:"parentToolCallId"`
			Message          borrowJSON `json:"message"`
		}
		parseErr := json.Unmarshal(raw, &e)
		if e.Type == "session" {
			break
		}
		if parseErr != nil {
			continue
		}
		if e.Type == "session_info" {
			v.Name = e.Name
		} else if e.Type == "message" && e.ParentToolCallID == "" {
			var m struct {
				Role             string     `json:"role"`
				ParentToolCallID string     `json:"parentToolCallId"`
				Content          borrowJSON `json:"content"`
			}
			if json.Unmarshal(e.Message, &m) == nil && m.Role == "user" && m.ParentToolCallID == "" {
				v.FirstMessage = userText(json.RawMessage(m.Content))
			}
		}
	}
	return v, nil
}
