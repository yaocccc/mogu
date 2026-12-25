package session

import (
	"context"
	"errors"
	"fmt"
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

// Serialize allocation and persistence so simultaneous forks in this process
// cannot choose the same name.
var forkNameMu sync.Mutex

// PersistNumbered writes a validated prefix without building a second RPC-sized
// buffer. The UI prepares its projection from the resulting file identity.
// Pre-write errors wrap ErrForkNotWritten; post-create write errors do not.
func (p *ForkPlan) PersistNumbered(ctx context.Context, root, sourcePath, sourceID, cwd, name string) (Fork, error) {
	preWrite := func(err error) error { return errors.Join(ErrForkNotWritten, err) }
	if err := ctx.Err(); err != nil {
		return Fork{}, preWrite(err)
	}
	if cwd == "" {
		return Fork{}, preWrite(fmt.Errorf("fork source project directory is unavailable"))
	}
	cleanCWD, err := filepath.Abs(cwd)
	if err != nil {
		return Fork{}, preWrite(err)
	}

	forkNameMu.Lock()
	defer forkNameMu.Unlock()
	if err := ctx.Err(); err != nil {
		return Fork{}, preWrite(err)
	}

	var names []string
	sessionsDir := filepath.Clean(filepath.Join(root, "sessions"))
	if root != "" {
		agentRoot, err := openCheckedRoot(nil, root, true, false)
		if err != nil {
			return Fork{}, preWrite(err)
		}
		if agentRoot != nil {
			defer agentRoot.Close()
			sessionsRoot, err := openCheckedRoot(agentRoot, "sessions", true, true)
			if err != nil {
				return Fork{}, preWrite(err)
			}
			if sessionsRoot != nil {
				defer sessionsRoot.Close()
				if err := walkForkRoot(ctx, sessionsRoot, cleanCWD, &names); err != nil {
					return Fork{}, preWrite(err)
				}
			}
		}
	}
	// Explicitly opened sessions may live outside the configured session root.
	sourceDir := filepath.Clean(filepath.Dir(sourcePath))
	rel, relErr := filepath.Rel(sessionsDir, sourceDir)
	if root == "" || relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		dirRoot, err := openCheckedRoot(nil, sourceDir, false, false)
		if err != nil {
			return Fork{}, preWrite(err)
		}
		defer dirRoot.Close()
		if err := walkForkRoot(ctx, dirRoot, cleanCWD, &names); err != nil {
			return Fork{}, preWrite(err)
		}
	}
	name, err = nextForkName(name, names)
	if err != nil {
		return Fork{}, preWrite(err)
	}
	return p.create(ctx, sourcePath, sourceID, cwd, name)
}

func openCheckedRoot(parent *os.Root, path string, allowMissing, skipNonDir bool) (*os.Root, error) {
	var (
		st  os.FileInfo
		err error
	)
	if parent == nil {
		st, err = os.Lstat(path)
	} else {
		st, err = parent.Lstat(path)
	}
	if errors.Is(err, fs.ErrNotExist) && allowMissing {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		if skipNonDir {
			return nil, nil
		}
		return nil, fmt.Errorf("fork scan path is not a directory")
	}
	var dirRoot *os.Root
	if parent == nil {
		dirRoot, err = os.OpenRoot(path)
	} else {
		dirRoot, err = parent.OpenRoot(path)
	}
	if err != nil {
		return nil, err
	}
	if opened, err := dirRoot.Stat("."); err != nil || !os.SameFile(st, opened) {
		_ = dirRoot.Close()
		return nil, fmt.Errorf("fork scan directory changed while opening")
	}
	return dirRoot, nil
}

func walkForkRoot(ctx context.Context, dirRoot *os.Root, cwd string, names *[]string) error {
	return fs.WalkDir(dirRoot.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			if rel == "." {
				return walkErr
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() || filepath.Ext(rel) != ".jsonl" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return ctx.Err()
		}
		var summary Summary
		err = scan.VisitRegular(
			func() (*os.File, error) { return dirRoot.OpenFile(rel, scan.OpenReadOnlyFlags, 0) },
			info,
			func() (os.FileInfo, error) { return dirRoot.Lstat(rel) },
			rel,
			func(f *os.File, opened os.FileInfo) error {
				var readErr error
				summary, readErr = readSessionSummary(scan.Cancellable(ctx, f), rel, cwd, opened)
				return readErr
			},
		)
		if err != nil {
			return ctx.Err() // Skip transient sibling errors (vanished, replaced, unreadable, FIFO).
		}
		if summary.Name != "" {
			*names = append(*names, summary.Name)
		}
		return nil
	})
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
