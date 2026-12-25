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
	lockPath, readyPath := filepath.Join(dir, "lease"), filepath.Join(dir, "ready")
	lock, err := os.Create(lockPath)
	require.NoError(t, err)
	defer lock.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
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

	waitUntil := func(timeout time.Duration, msg string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(timeout); !cond(); time.Sleep(5 * time.Millisecond) {
			require.That(t, time.Now().Before(deadline), msg)
		}
	}
	waitUntil(5*time.Second, "child did not acquire lock in time", func() bool {
		_, err := os.Stat(readyPath)
		return err == nil
	})
	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	require.That(t, errors.Is(err, syscall.EWOULDBLOCK), "child must hold flock before cancel", err)

	cancel()
	_ = cmd.Wait()
	waitUntil(3*time.Second, "descendant kept flock after SetGroupCancel", func() bool {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		require.That(t, err == nil || errors.Is(err, syscall.EWOULDBLOCK), err)
		return err == nil
	})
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
