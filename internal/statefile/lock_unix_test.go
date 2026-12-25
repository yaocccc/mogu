//go:build unix && !aix

package statefile

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/yaocccc/mogu/internal/require"
)

func TestLockForReportsContention(t *testing.T) {
	open := func(path string) *os.File {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
		require.NoError(t, err)
		t.Cleanup(func() { f.Close() })
		return f
	}
	first := open(t.TempDir() + "/projects.json.lock")
	second := open(first.Name())
	require.NoError(t, LockFor(first, 0))
	if err := LockFor(second, time.Millisecond); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("contended lock returned %v", err)
	}
}

func TestLockWaitsAndRespectsCancel(t *testing.T) {
	open := func(path string) *os.File {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
		require.NoError(t, err)
		return f
	}
	path := t.TempDir() + "/state.lock"
	first := open(path)
	defer first.Close()
	second := open(path)
	defer second.Close()
	require.NoError(t, Lock(t.Context(), first))

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	require.That(t, errors.Is(Lock(ctx, second), context.DeadlineExceeded), "contended Lock did not respect cancel")

	require.NoError(t, first.Close())
	require.NoError(t, Lock(t.Context(), second))
}
