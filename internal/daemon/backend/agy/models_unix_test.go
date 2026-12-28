//go:build unix

package agy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func TestModelsLeaderExitReleasesDescendants(t *testing.T) {
	testModelsLeaderExit(t, "closed")
}

func TestModelsLeaderExitWithInheritedStdout(t *testing.T) {
	testModelsLeaderExit(t, "inherited")
}

func TestModelsOverflowReleasesDescendants(t *testing.T) {
	testModelsLeaderExit(t, "overflow")
}

func testModelsLeaderExit(t *testing.T, mode string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("requires non-reaping exit observation")
	}
	dir := t.TempDir()
	open := func(name string) *os.File {
		t.Helper()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	lease, gate := open("probe.lease"), open("probe.gate")
	if err := syscall.Flock(int(gate.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	// The child always inherits the lock. Keeping stdout open additionally
	// requires cleanup before pipe drain. The gate releases it on failure.
	t.Setenv("PROBE_STDOUT", mode)
	const script = `#!/usr/bin/env python3
import fcntl, os, signal
lease = open(__file__ + '.lease', 'a')
fcntl.flock(lease, fcntl.LOCK_EX)
if os.fork() == 0:
    signal.alarm(10)
    if os.environ['PROBE_STDOUT'] == 'closed':
        os.close(1)
    fcntl.flock(open(__file__ + '.gate'), fcntl.LOCK_EX)
    os._exit(0)
if os.environ['PROBE_STDOUT'] == 'overflow':
    print('x' * (5 << 20))
else:
    print('gemini-4-flash  Gemini 4 Flash')
`
	bin := filepath.Join(dir, "probe")
	root := filepath.Join(dir, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	d, err := New(Config{Bin: bin, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	rows, err := d.Models(t.Context(), "")
	if mode == "overflow" {
		if !errors.Is(err, driver.ErrUnavailable) || err.Error() != driver.ErrUnavailable.Error()+": agy models output too large" || len(rows) != 0 {
			t.Fatalf("models overflow: %d rows, %v", len(rows), err)
		}
	} else if err != nil || len(rows) != 1 {
		t.Fatalf("models: %v, %v", rows, err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		err := syscall.Flock(int(lease.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			t.Fatalf("models descendant kept the lease after successful leader exit: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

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
