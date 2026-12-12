//go:build unix

package native

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestLeaseChild(t *testing.T) {
	mode := os.Getenv("MOGU_TEST_CODEX_LOCK_MODE")
	if mode == "" {
		return
	}
	s, e := NewScope(os.Getenv("MOGU_TEST_CODEX_LOCK_ROOT"), "account-B")
	require.NoError(t, e)
	k, e := s.Key("th")
	require.NoError(t, e)
	l, e := s.Acquire(k)
	switch mode {
	case "busy":
		require.Thatf(t, errors.Is(e, driver.ErrBusy), "want external exclusion: %v", e)
	case "crash":
		require.NoError(t, e)
		if e = l.Check(); e != nil {
			t.Fatal(e)
		}
		os.Exit(23)
	default:
		t.Fatal("invalid mode")
	}
}
func TestCrossDaemonWriterLease(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s, k := scopeForTest(t)
	l, e := s.Acquire(k)
	require.NoError(t, e)
	run := func(mode string) error {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestLeaseChild$")
		cmd.Env = append(os.Environ(), "MOGU_STATE_DIR="+t.TempDir(), "MOGU_TEST_CODEX_LOCK_ROOT="+s.Root(), "MOGU_TEST_CODEX_LOCK_MODE="+mode)
		cmd.Stdout = os.Stderr
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
	if e = run("busy"); e != nil {
		t.Fatal(e)
	}
	if e = l.Check(); e != nil {
		t.Fatal(e)
	}
	if e = l.Close(); e != nil {
		t.Fatal(e)
	}
	if e = l.Close(); e != nil {
		t.Fatal(e)
	}
	require.That(t, errors.Is(l.Check(), driver.ErrClosed), "stale lease still usable")
	var exit *exec.ExitError
	if e = run("crash"); !errors.As(e, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("wrong termination: %v", e)
	}
	if _, e = s.Acquire(k); !errors.Is(e, ErrOwnership) {
		t.Fatalf("must not reclaim unclean unknown writer: %v", e)
	}
	other, _ := s.Key("other")
	l, e = s.Acquire(other)
	require.NoError(t, e)
	if e = l.Close(); e != nil {
		t.Fatal(e)
	}
}
func TestLeaseRejectsUnsafeRegistry(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	s, k := scopeForTest(t)
	other := t.TempDir()
	require.NoError(t, os.Symlink(other, filepath.Join(home, ".config")))
	if _, e := s.Acquire(k); e == nil {
		t.Fatal("symlink config traversed")
	}
	if entries, e := os.ReadDir(other); e != nil || len(entries) != 0 {
		t.Fatal("wrote through symlink")
	}
}
