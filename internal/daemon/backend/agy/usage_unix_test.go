//go:build unix

package agy_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy"
)

func TestUsageContextCancelKillsProcessGroup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(home, "usage.lease")
	readyPath := filepath.Join(home, "usage.ready")
	hangBin := filepath.Join(home, "fake-usage-hang")
	lock, err := os.Create(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()

	const hangScript = `#!/usr/bin/env python3
import fcntl, os, signal, sys
assert sys.argv[1:] == ["usage", "--json"], sys.argv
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

	d, err := agy.New(agy.Config{Bin: hangBin, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := d.UsageFor(ctx, "antigravity"); done <- e }()

	waitFor := func(timeout time.Duration, msg string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(timeout); !cond(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(msg)
			}
		}
	}
	waitFor(5*time.Second, "usage descendant did not acquire flock in time", func() bool {
		_, err := os.Stat(readyPath)
		return err == nil
	})
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	waitFor(3*time.Second, "agy usage descendant held flock after cancel", func() bool {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err != nil && !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Fatalf("flock: %v", err)
		}
		return err == nil
	})
}
