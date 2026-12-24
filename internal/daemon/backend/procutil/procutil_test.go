//go:build unix

package procutil

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestSetGroupCancelKillsDescendants(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "lease")
	lock, err := os.Create(lockPath)
	require.NoError(t, err)
	defer lock.Close()

	readyPath := filepath.Join(dir, "ready")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// Leader spawns a background child that holds a flock and inherits stdout.
	cmd := exec.CommandContext(ctx, "python3", "-c", `
import fcntl, os, signal, sys
fd = open(sys.argv[1], "r")
if os.fork() == 0:
    fcntl.flock(fd, fcntl.LOCK_EX)
    open(sys.argv[2], "w").write("ok")
    signal.pause()
signal.pause()
`, lockPath, readyPath)
	require.NoError(t, SetGroupCancel(cmd, time.Second))
	require.NoError(t, cmd.Start())

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(readyPath); err == nil {
			break
		}
		require.That(t, time.Now().Before(deadline), "child did not acquire lock in time")
		time.Sleep(5 * time.Millisecond)
	}

	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	require.That(t, errors.Is(err, syscall.EWOULDBLOCK), "child must hold flock before cancel", err)

	cancel()
	_ = cmd.Wait()

	// Process-group SIGKILL must have terminated the background child holding the lock.
	deadline = time.Now().Add(3 * time.Second)
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		require.That(t, errors.Is(err, syscall.EWOULDBLOCK) && time.Now().Before(deadline), "descendant kept flock after SetGroupCancel", err)
		time.Sleep(5 * time.Millisecond)
	}
}

func TestObserveExitPinsUnreapedLeader(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 0")
	require.NoError(t, SetGroup(cmd))
	require.NoError(t, cmd.Start())
	done := make(chan struct{})
	defer close(done)
	require.NoError(t, ObserveExit(cmd.Process.Pid, done))
	require.NoError(t, KillGroup(cmd))
	require.NoError(t, cmd.Wait())
}
