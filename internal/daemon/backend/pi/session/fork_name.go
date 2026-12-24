package session

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	scan "github.com/yaocccc/mogu/internal/daemon/backend/activity"
)

// ErrForkNotWritten is positive evidence that PersistNumbered failed before
// creating the child session file on disk.
var ErrForkNotWritten = errors.New("fork not written")

// Serialize allocation and persistence per (root, project) scope so
// simultaneous forks in the same project cannot choose the same name while
// forks in unrelated projects proceed concurrently and respect ctx cancellation.
type forkLockEntry struct {
	ch   chan struct{}
	refs int
}

var (
	forkLocksMu sync.Mutex
	forkLocks   = map[string]*forkLockEntry{}
)

func lockForkScope(ctx context.Context, key string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	forkLocksMu.Lock()
	e := forkLocks[key]
	if e == nil {
		e = &forkLockEntry{ch: make(chan struct{}, 1)}
		forkLocks[key] = e
	}
	e.refs++
	forkLocksMu.Unlock()

	releaseRef := func() {
		forkLocksMu.Lock()
		e.refs--
		if e.refs == 0 && forkLocks[key] == e {
			delete(forkLocks, key)
		}
		forkLocksMu.Unlock()
	}

	select {
	case e.ch <- struct{}{}:
	case <-ctx.Done():
		releaseRef()
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		<-e.ch
		releaseRef()
		return nil, err
	}
	return func() {
		<-e.ch
		releaseRef()
	}, nil
}

// PersistNumbered writes a validated prefix without building a second RPC-sized
// buffer. The UI prepares its projection from the resulting file identity.
// Pre-write errors (cancellation, validation, naming scan, exclusive create
// failure) wrap ErrForkNotWritten; post-create write errors do not.
func (p *ForkPlan) PersistNumbered(ctx context.Context, root, sourcePath, sourceID, cwd, name string) (Fork, error) {
	if err := ctx.Err(); err != nil {
		return Fork{}, errors.Join(ErrForkNotWritten, err)
	}
	if cwd == "" {
		return Fork{}, errors.Join(ErrForkNotWritten, fmt.Errorf("fork source project directory is unavailable"))
	}
	absCWD, err := filepath.Abs(cwd)
	if err != nil {
		return Fork{}, errors.Join(ErrForkNotWritten, err)
	}
	cleanCWD := filepath.Clean(absCWD)
	scopeKey := filepath.Clean(root) + "\x00" + cleanCWD
	unlock, err := lockForkScope(ctx, scopeKey)
	if err != nil {
		return Fork{}, errors.Join(ErrForkNotWritten, err)
	}
	defer unlock()

	names, err := scanForkNames(ctx, root, sourcePath, cleanCWD)
	if err != nil {
		return Fork{}, errors.Join(ErrForkNotWritten, err)
	}
	name, err = nextForkName(name, names)
	if err != nil {
		return Fork{}, errors.Join(ErrForkNotWritten, err)
	}
	return p.create(ctx, sourcePath, sourceID, cwd, name)
}

func scanForkNames(ctx context.Context, root, sourcePath, cwd string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var names []string
	if root != "" {
		st, err := os.Lstat(root)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if err == nil {
			if !st.IsDir() {
				return nil, fmt.Errorf("session root is not a directory")
			}
			agentRoot, err := os.OpenRoot(root)
			if err != nil {
				return nil, err
			}
			defer agentRoot.Close()
			if opened, err := agentRoot.Stat("."); err != nil || !os.SameFile(st, opened) {
				return nil, fmt.Errorf("session root changed while opening")
			}
			if sessBefore, err := agentRoot.Lstat("sessions"); err == nil && sessBefore.IsDir() {
				sessionsRoot, err := agentRoot.OpenRoot("sessions")
				if err != nil {
					return nil, err
				}
				defer sessionsRoot.Close()
				if opened, err := sessionsRoot.Stat("."); err != nil || !os.SameFile(sessBefore, opened) {
					return nil, fmt.Errorf("sessions directory changed while opening")
				}
				if err := scanForkDir(ctx, sessionsRoot, cwd, &names); err != nil {
					return nil, err
				}
			} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
		}
	}
	// Explicitly opened sessions may live outside the configured session root.
	// Avoid scanning their directory twice when root/sessions already covered it.
	sessionsDir := filepath.Clean(filepath.Join(root, "sessions"))
	sourceDir := filepath.Clean(filepath.Dir(sourcePath))
	rel, relErr := filepath.Rel(sessionsDir, sourceDir)
	if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		st, err := os.Lstat(sourceDir)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			return nil, fmt.Errorf("fork source directory is not a directory")
		}
		dirRoot, err := os.OpenRoot(sourceDir)
		if err != nil {
			return nil, err
		}
		defer dirRoot.Close()
		if opened, err := dirRoot.Stat("."); err != nil || !os.SameFile(st, opened) {
			return nil, fmt.Errorf("fork source directory changed while opening")
		}
		if err := scanForkDir(ctx, dirRoot, cwd, &names); err != nil {
			return nil, err
		}
	}
	return names, nil
}

var errForkFileChanged = errors.New("fork scan file changed")

func scanForkDir(ctx context.Context, dirRoot *os.Root, cwd string, names *[]string) error {
	return fs.WalkDir(dirRoot.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			if rel == "." {
				return walkErr
			}
			// Skip transient or unreadable unrelated child entries.
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() || filepath.Ext(rel) != ".jsonl" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return ctx.Err()
		}
		name, matched, err := readForkDirFileName(ctx, dirRoot, rel, info, cwd)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// Skip transient unrelated file errors (vanished, replaced, unreadable, FIFO).
			return nil
		}
		if matched && name != "" {
			*names = append(*names, name)
		}
		return nil
	})
}

func readForkDirFileName(ctx context.Context, dirRoot *os.Root, rel string, before os.FileInfo, cwd string) (string, bool, error) {
	for attempt := range 2 {
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		if attempt > 0 {
			var err error
			before, err = dirRoot.Lstat(rel)
			if err != nil || !before.Mode().IsRegular() {
				return "", false, err
			}
		}
		name, matched, err := readForkFileOnce(ctx, dirRoot, rel, before, cwd)
		if errors.Is(err, errForkFileChanged) && attempt == 0 {
			continue
		}
		return name, matched, err
	}
	return "", false, errForkFileChanged
}

func readForkFileOnce(ctx context.Context, dirRoot *os.Root, rel string, before os.FileInfo, cwd string) (string, bool, error) {
	f, err := dirRoot.OpenFile(rel, openReadOnlyFlags, 0)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return "", false, errForkFileChanged
	}
	name, matched, err := readSessionName(ctx, f, cwd)
	if err != nil {
		return "", false, err
	}
	if !matched {
		return "", false, nil
	}
	current, err := dirRoot.Lstat(rel)
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(opened, current) {
		return "", false, errForkFileChanged
	}
	return name, true, nil
}

// readSessionName reads only the header to check project CWD, and for matching
// sessions scans solely for session_info renames without decoding messages.
func readSessionName(ctx context.Context, f io.Reader, cwd string) (string, bool, error) {
	r := bufio.NewReaderSize(scan.Cancellable(ctx, f), 512)
	raw, err := readScanRecord(r, nil)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", false, err
	}
	var header struct{ Type, Cwd string }
	if json.Unmarshal(raw, &header) != nil || header.Type != "session" {
		return "", false, nil
	}
	if filepath.Clean(header.Cwd) != cwd {
		return "", false, nil
	}
	if errors.Is(err, io.EOF) {
		return "", true, nil
	}
	// Promote to a 32 KiB buffer only for files belonging to this project.
	r = bufio.NewReaderSize(r, 32*1024)
	var name string
	for !errors.Is(err, io.EOF) {
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		raw, err = readScanRecord(r, raw[:0])
		if err != nil && !errors.Is(err, io.EOF) {
			return "", false, err
		}
		if !bytes.Contains(raw, []byte(`"session`)) && !bytes.Contains(raw, []byte(`\u`)) {
			continue
		}
		var e struct{ Type, Name string }
		parseErr := json.Unmarshal(raw, &e)
		if e.Type == "session" {
			break
		}
		if parseErr == nil && e.Type == "session_info" {
			name = e.Name
		}
	}
	return name, true, nil
}

func forkNameParts(name string) (int, string) {
	if !strings.HasPrefix(name, "[") {
		return 0, name
	}
	end := strings.IndexByte(name, ']')
	if end < 2 {
		return 0, name
	}
	n, err := strconv.Atoi(name[1:end])
	if err != nil || n < 1 {
		return 0, name
	}
	return n, name[end+1:]
}

func nextForkName(name string, names []string) (string, error) {
	n, base := forkNameParts(name)
	for _, saved := range names {
		index, candidate := forkNameParts(saved)
		if candidate == base && index > n {
			n = index
		}
	}
	if n == int(^uint(0)>>1) {
		return "", fmt.Errorf("fork name counter exhausted")
	}
	return fmt.Sprintf("[%d]%s", n+1, base), nil
}
