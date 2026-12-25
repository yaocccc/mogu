//go:build unix

package agy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestModelsContextCancelKillsProcessGroup(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	lockPath, readyPath, hangBin := filepath.Join(base, "models.lease"), filepath.Join(base, "models.ready"), filepath.Join(base, "fake-models-hang")
	lock, err := os.Create(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	const hangScript = `#!/usr/bin/env python3
import fcntl, os, signal
fd = open(os.environ["LEASE_PATH"], "r")
if os.fork() == 0:
    fcntl.flock(fd, fcntl.LOCK_EX)
    open(os.environ["READY_PATH"], "w").write("1")
    signal.pause()
signal.pause()
`
	if err := os.WriteFile(hangBin, []byte(hangScript), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LEASE_PATH", lockPath)
	t.Setenv("READY_PATH", readyPath)
	d, err := New(Config{Bin: hangBin, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := d.Models(ctx, ""); done <- e }()

	waitFor := func(timeout time.Duration, msg string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(timeout); !cond(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(msg)
			}
		}
	}
	waitFor(5*time.Second, "models descendant did not acquire flock in time", func() bool {
		_, err := os.Stat(readyPath)
		return err == nil
	})
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	waitFor(3*time.Second, "agy models descendant held flock after cancel", func() bool {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err != nil && !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Fatalf("flock: %v", err)
		}
		return err == nil
	})
}
