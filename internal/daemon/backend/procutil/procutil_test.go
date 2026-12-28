//go:build unix

package procutil

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestRunGroupWaitDelay(t *testing.T) {
	// The child leaves the group before the leader exits. Its inherited
	// pipe stays open until WaitDelay closes our end (or the failsafe fires).
	cmd := exec.CommandContext(t.Context(), "python3", "-c", `
import os, select
r, w = os.pipe()
if os.fork() == 0:
    os.setsid()
    os.write(w, b'!')
    poll = select.poll()
    poll.register(1, 0)
    poll.poll(5000)
    os._exit(0)
os.close(w)
assert os.read(r, 1) == b'!'
`)
	cmd.Stdout = new(bytes.Buffer)
	if err := RunGroup(cmd, 50*time.Millisecond); !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("abandoned pipe: %v", err)
	}
}

func TestRunGroupLaunchFailure(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), filepath.Join(t.TempDir(), "missing"))
	err := RunGroup(cmd, time.Second)
	if !errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrCleanup) || cmd.Process != nil {
		t.Fatalf("unexpected launch result: %v, %v", err, cmd.Process)
	}
}

func TestRunGroupCancelKillsDescendants(t *testing.T) {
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
	done := make(chan error, 1)
	go func() { done <- RunGroup(cmd, time.Second) }()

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
	require.That(t, <-done != nil, "canceled command succeeded")
	waitUntil(3*time.Second, "descendant kept flock after RunGroup", func() bool {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		require.That(t, err == nil || errors.Is(err, syscall.EWOULDBLOCK), err)
		return err == nil
	})
}

func TestObserveExitPinsUnreapedLeader(t *testing.T) {
	done := make(chan struct{})
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		// The writer fallback is driven by shutdown, not by child exit.
		close(done)
		require.NoError(t, ObserveExit(1, done))
		return
	}
	defer close(done)
	cmd := exec.Command("sh", "-c", "exit 0")
	require.NoError(t, SetGroup(cmd))
	require.NoError(t, cmd.Start())
	require.NoError(t, ObserveExit(cmd.Process.Pid, done))
	require.NoError(t, KillGroup(cmd))
	require.NoError(t, cmd.Wait())
}
