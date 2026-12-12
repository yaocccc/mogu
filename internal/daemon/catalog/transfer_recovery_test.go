package catalog

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The child inherits only a working directory provided by its test parent; no
// state path or PID is read from a user's environment. It exits without Close.
func TestMultiBackendHandoffProcessExit(t *testing.T) {
	if os.Getenv("MOGU_TEST_HANDOFF_EXIT") == "1" {
		root, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		// Require a fresh test-owned directory initialized by the parent.
		if _, err = os.Stat(filepath.Join(root, "fixture")); err != nil {
			t.Fatal(err)
		}
		s := testStore(t, filepath.Join(root, "state"))
		a, b := native("pi", "a", "/project"), native("fake", "b", "/project")
		l := observe(t, s, "a", a)
		if err = s.Claim(t.Context(), l.ID, "b", b); err != nil {
			t.Fatal(err)
		}
		p := planFor(t, s, l.ID, "op", b.Key, "p10", "", 10)
		if err = s.BeginTransfer(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		os.Exit(42)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "fixture"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestMultiBackendHandoffProcessExit$")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "MOGU_TEST_HANDOFF_EXIT=1")
	out, err := cmd.CombinedOutput()
	var x *exec.ExitError
	if !errors.As(err, &x) || x.ExitCode() != 42 {
		t.Fatalf("fixture did not interrupt after the barrier: %v: %s", err, out)
	}
	ctx := t.Context()
	s := testStore(t, filepath.Join(root, "state"))
	if err = s.RecoverOperations(ctx); err != nil {
		t.Fatal(err)
	}
	o, err := s.Operation(ctx, "op")
	if err != nil || o.State != "unknown" {
		t.Fatal(o, err)
	}
	ts, err := s.Transfers(ctx, o.LogicalID)
	if err != nil || len(ts) != 1 || ts[0].State != "unknown" {
		t.Fatal(ts, err)
	}
	if gs := segmentList(t, s, o.LogicalID); len(gs) != 1 || gs[0] != ts[0].Source {
		t.Fatal(gs)
	}
	if err = s.BeginTransfer(ctx, ts[0].TransferPlan); err == nil {
		t.Fatal("replayed interrupted dispatch")
	}
}

func TestMultiBackendHandoffExclusive(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state")
	s := testStore(t, path)
	id := observe(t, s, "a", native("pi", "a", "/project")).ID
	b := native("fake", "b", "/project")
	if err := s.Claim(ctx, id, "b", b); err != nil {
		t.Fatal(err)
	}
	p := planFor(t, s, id, "one", b.Key, "p10", "", 10)
	q := planFor(t, s, id, "two", b.Key, "p10", "", 10)
	s2 := testStore(t, path)
	start := make(chan struct{})
	c := make(chan error, 2)
	go func() { <-start; c <- s.BeginTransfer(ctx, p) }()
	go func() { <-start; c <- s2.BeginTransfer(ctx, q) }()
	close(start)
	var grants, blocked int
	for range 2 {
		err := <-c
		switch {
		case err == nil:
			grants++
		case errors.Is(err, ErrUnresolved):
			blocked++
		default:
			t.Fatal(err)
		}
	}
	if grants != 1 || blocked != 1 {
		t.Fatal(grants, blocked)
	}
	ts, err := s.Transfers(ctx, id)
	if err != nil || len(ts) != 1 || ts[0].State != "attempting" {
		t.Fatal(ts, err)
	}
}
