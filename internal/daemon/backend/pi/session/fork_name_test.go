package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestNextForkName(t *testing.T) {
	for _, tc := range []struct {
		source string
		names  []string
		want   string
	}{
		{"Original", nil, "[1]Original"},
		{"Original", []string{"[1]Original", "[3]Original", "[9]Other"}, "[4]Original"},
		{"[1]Original", []string{"[2]Original"}, "[3]Original"},
		{"[7]Original", nil, "[8]Original"},
		{"[notes]Original", nil, "[1][notes]Original"},
		{"中文名称", []string{"[1]中文名称"}, "[2]中文名称"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			got, err := nextForkName(tc.source, tc.names)
			require.Thatf(t, err == nil && got == tc.want, "got %q, %v; want %q", got, err, tc.want)
		})
	}
}

func TestCreateNumberedForkProjectScope(t *testing.T) {
	for _, outside := range []bool{false, true} {
		t.Run(fmt.Sprintf("outside=%t", outside), func(t *testing.T) {
			path, snapshot := forkSource(t)
			root := t.TempDir()
			const cwd = "/tmp" // Matches forkSource's project.
			if !outside {
				dir := filepath.Join(root, "sessions", "source")
				require.NoError(t, os.MkdirAll(dir, 0700))
				moved := filepath.Join(dir, "source.jsonl")
				require.NoError(t, os.Rename(path, moved))
				path = moved
			}
			writeSessionFixture(t, root, "cwd/session", summaryFixture(cwd, "[3]Original", "", "same project"))
			writeSessionFixture(t, root, "other/sessions/cwd/session", summaryFixture(t.TempDir(), "[99]Original", "", "other project"))
			foreignSibling := filepath.Join(filepath.Dir(path), "other-project.jsonl")
			require.NoError(t, os.WriteFile(foreignSibling, summaryFixture(t.TempDir(), "[999]Original", "", "other project"), 0600))
			want := "[4]Original"
			if outside {
				local := filepath.Join(filepath.Dir(path), "same-project.jsonl")
				require.NoError(t, os.WriteFile(local, summaryFixture(cwd, "[5]Original", "", "same project"), 0600))
				want = "[6]Original"
			}
			fork, err := createNumberedTestFork(root, path, "original", cwd, "Original", "selected", snapshot)
			require.Thatf(t, err == nil && fork.Name == want, "project-scoped fork: %+v %v; want %q", fork, err, want)
		})
	}
}

func TestCreateNumberedForkRequiresProject(t *testing.T) {
	path, snapshot := forkSource(t)
	if _, err := createNumberedTestFork(t.TempDir(), path, "original", "", "Original", "selected", snapshot); err == nil {
		t.Fatal("missing project silently fell back to a global scan")
	}
	files, err := os.ReadDir(filepath.Dir(path))
	require.Thatf(t, err == nil && len(files) == 1, "missing project created a fork: %v %v", files, err)
}

func TestCreateNumberedForkObservesRenames(t *testing.T) {
	path, snapshot := forkSource(t)
	root := t.TempDir()
	first, err := createNumberedTestFork(root, path, "original", "/tmp", "Original", "selected", snapshot)
	require.NoError(t, err)
	file, err := os.OpenFile(first.Path, os.O_APPEND|os.O_WRONLY, 0600)
	require.NoError(t, err)
	_, err = file.WriteString("{\"type\":\"session_info\",\"name\":\"[9]Original\"}\n")
	closeErr := file.Close()
	require.Thatf(t, err == nil && closeErr == nil, "rename: %v %v", err, closeErr)
	next, err := createNumberedTestFork(root, path, "original", "/tmp", "Original", "selected", snapshot)
	require.Thatf(t, err == nil && next.Name == "[10]Original", "fork numbering ignored external rename: %+v %v", next, err)
}

func TestCreateNumberedForkPersistsUniqueNames(t *testing.T) {
	path, snapshot := forkSource(t)
	root := t.TempDir() // Also exercises sessions opened outside the configured root.
	first, err := createNumberedTestFork(root, path, "original", "/tmp", "Original", "selected", snapshot)
	require.Thatf(t, err == nil && first.Name == "[1]Original", "first: %+v %v", first, err)
	nested, err := createNumberedTestFork(root, first.Path, first.ID, first.Cwd, first.Name, "selected", forkEntries(t, first))
	require.Thatf(t, err == nil && nested.Name == "[2]Original", "nested: %+v %v", nested, err)
	var wg sync.WaitGroup
	results := make(chan Fork, 3)
	for i := 0; i < 3; i++ {
		wg.Go(func() {
			fork, err := createNumberedTestFork(root, path, "original", "/tmp", "Original", "selected", snapshot)
			if err != nil {
				t.Error(err)
				return
			}
			results <- fork
		})
	}
	wg.Wait()
	close(results)
	names := map[string]bool{}
	for fork := range results {
		names[fork.Name] = true
	}
	for i := 3; i <= 5; i++ {
		require.Thatf(t, names[fmt.Sprintf("[%d]Original", i)], "unexpected names: %v", names)
	}
	list, err := listSessions(filepath.Dir(path), "")
	require.NoError(t, err)
	for _, saved := range list {
		delete(names, saved.Name)
	}
	require.Thatf(t, len(names) == 0, "names not persisted: %v", names)
}

func TestPersistNumberedCanceledAndProjectLocks(t *testing.T) {
	path, snapshot := forkSource(t)
	root := t.TempDir()
	plan, err := PrepareFork("selected", snapshot)
	require.NoError(t, err)

	// Already canceled context fails pre-write with ErrForkNotWritten + context.Canceled.
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = plan.PersistNumbered(canceled, root, path, "original", "/tmp", "Original")
	require.That(t, errors.Is(err, ErrForkNotWritten) && errors.Is(err, context.Canceled), err)

	// Hold scope lock for project A; verify project B acquires immediately while
	// a second waiter on project A unblocks on ctx cancellation with ErrForkNotWritten.
	absTmp, err := filepath.Abs("/tmp")
	require.NoError(t, err)
	keyA := filepath.Clean(root) + "\x00" + filepath.Clean(absTmp)
	unlockA, err := lockForkScope(t.Context(), keyA)
	require.NoError(t, err)
	defer unlockA()

	unlockB, err := lockForkScope(t.Context(), filepath.Clean(root)+"\x00/other-project")
	require.NoError(t, err)
	unlockB()

	waitCtx, waitCancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer waitCancel()
	_, err = plan.PersistNumbered(waitCtx, root, path, "original", "/tmp", "Original")
	require.That(t, errors.Is(err, ErrForkNotWritten) && errors.Is(err, context.DeadlineExceeded), err)

	// No child files were created by any failed call.
	files, err := os.ReadDir(filepath.Dir(path))
	require.That(t, err == nil && len(files) == 1, files, err)
}
