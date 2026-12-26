//go:build unix

package session

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestPersistNumberedSkipsFIFOAndUnreadableSiblings(t *testing.T) {
	t.Parallel()
	path, snapshot := forkSource(t)
	root := t.TempDir()
	const cwd = "/tmp"
	writeSessionFixture(t, root, "proj/existing", summaryFixture(cwd, "[4]Original", "", "same project"))

	// Unreadable sibling and FIFO must not block or fail fork numbering.
	unreadable := filepath.Join(root, "sessions", "proj", "unreadable.jsonl")
	require.NoError(t, os.WriteFile(unreadable, []byte("secret"), 0000))
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0600) })

	fifo := filepath.Join(root, "sessions", "proj", "pipe.jsonl")
	require.NoError(t, syscall.Mkfifo(fifo, 0600))

	link := filepath.Join(root, "sessions", "proj", "link.jsonl")
	require.NoError(t, os.Symlink(path, link))

	fork, err := createNumberedTestFork(root, path, "original", cwd, "Original", "selected", snapshot)
	require.NoError(t, err)
	require.Thatf(t, fork.Name == "[5]Original", "got %q, want [5]Original", fork.Name)

	// Symlinked session root must be rejected pre-write with ErrForkNotWritten.
	symlinkRoot := filepath.Join(t.TempDir(), "agent-link")
	require.NoError(t, os.Symlink(root, symlinkRoot))
	_, err = createNumberedTestFork(symlinkRoot, path, "original", cwd, "Original", "selected", snapshot)
	require.That(t, errors.Is(err, ErrForkNotWritten), err)
}
