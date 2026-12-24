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
	lockPath := filepath.Join(base, "models.lease")
	lock, err := os.Create(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	readyPath := filepath.Join(base, "models.ready")
	hangBin := filepath.Join(base, "fake-models-hang")
	hangScript := `#!/usr/bin/env python3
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
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, e := d.Models(ctx, ""); done <- e }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(readyPath); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("models descendant did not acquire flock in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			t.Fatalf("agy models descendant held flock after cancel: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
