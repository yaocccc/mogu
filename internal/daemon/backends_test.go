package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/require"
)

func TestAutoBackendCandidates(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("PI_BIN", filepath.Join(dir, "pi"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(dir, "agent"))
	t.Setenv("CODEX_HOME", filepath.Join(dir, "absent"))
	cfg := Config{AutoBackends: true}
	if entries := backendEntries(cfg); len(entries) != 1 || entries[0].ID != "pi" {
		t.Fatal(entries)
	}
	bin := filepath.Join(dir, "codex")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0700))
	if entries := backendEntries(Config{}); len(entries) != 1 || entries[0].ID != "pi" {
		t.Fatal("unexpected opt-in", entries)
	}
	if entries := backendEntries(cfg); len(entries) != 2 || entries[1].ID != "codex" || entries[1].Bin != bin {
		t.Fatal(entries)
	}
	for _, root := range []string{os.Getenv("CODEX_HOME"), "relative"} {
		t.Setenv("CODEX_HOME", root)
		r, err := configuredBackends(cfg)
		require.That(t, err == nil && len(r.Instances()) == 1 && r.Instances()[0].ID == "pi", r, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "absent")); !os.IsNotExist(err) {
		t.Fatal("created a Codex home", err)
	}
	for _, explicit := range [][]BackendConfig{{}, {{ID: "other", Driver: "pi", Enabled: true}}} {
		cfg.BackendConfigs = explicit
		r, err := configuredBackends(cfg)
		require.That(t, err == nil && len(r.Instances()) == len(explicit), r, err)
	}
}

func TestAutoBackendPrivateCodexHome(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("CODEX_HOME", t.TempDir())
	require.NoError(t, os.WriteFile(filepath.Join(dir, "codex"), []byte("#!/bin/sh\nexit 1\n"), 0700))
	cfg := Config{AutoBackends: true, AgentDir: t.TempDir(), Pi: filepath.Join(dir, "absent")}
	r, err := configureBackends(&cfg)
	require.That(t, err == nil && cfg.DefaultBackend == "pi", "unexpected default", cfg.DefaultBackend, err)
	if i, err := r.Writer("codex"); err != nil || i.Kind != "codex" {
		t.Fatal("missing native Codex adapter", err)
	}
}

func TestMultiBackendServerRegistry(t *testing.T) {
	config := func(t *testing.T) Config {
		return Config{Token: "test", NoPlanUsage: true, StateDir: privateStateDir(t), AgentDir: t.TempDir(), Cwd: t.TempDir()}
	}
	newServer := func(t *testing.T, cfg Config) *Server {
		t.Helper()
		s, err := New(cfg)
		require.NoError(t, err)
		t.Cleanup(func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		})
		return s
	}
	t.Run("default Pi reads local catalog without creating a session", func(t *testing.T) {
		cfg := config(t)
		// Build a fixture catalog and mark an executable available. No RPC
		// endpoint is required to assemble the server or preview a model.
		bin, err := os.Executable()
		require.NoError(t, err)
		t.Setenv("PI_BIN", bin)
		require.NoError(t, os.WriteFile(filepath.Join(cfg.AgentDir, "models.json"), []byte(`{"providers":{"p":{"models":[{"id":"m","name":"Test"}]}}}`), 0600))
		s := newServer(t, cfg)
		i, err := s.backends.Writer("pi")
		require.Thatf(t, err == nil && i.Kind == "pi" && len(s.backends.Instances()) == 1, "default registry: %v, %v", i, err)
		got, err := i.Driver.Models(t.Context(), cfg.Cwd)
		require.Thatf(t, err == nil && len(got) == 1 && got[0] == (driver.Model{Provider: "p", ID: "m", Name: "Test"}), "preview: %v, %v", got, err)
		if _, err := os.Lstat(filepath.Join(cfg.AgentDir, "sessions")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected native sessions directory: %v", err)
		}
	})
	t.Run("missing configured executable leaves read adapter available", func(t *testing.T) {
		cfg := config(t)
		cfg.Pi = filepath.Join(cfg.Cwd, "absent")
		s := newServer(t, cfg)
		if _, err := s.backends.Writer("pi"); !errors.Is(err, driver.ErrUnavailable) {
			t.Fatalf("writer: %v", err)
		}
		i, ok := s.backends.Lookup("pi")
		require.Thatf(t, ok && i.Driver != nil && i.HealthReason != "", "unavailable instance: %v", i)
	})
	t.Run("explicit registry has no implicit Pi", func(t *testing.T) {
		fake := drivertest.New(drivertest.Config{})
		r, err := driver.NewRegistry(driver.Instance{ID: "only", Kind: "fake", Driver: fake, Health: driver.Ready})
		require.NoError(t, err)
		cfg := config(t)
		cfg.Backends = r
		built, err := configuredBackends(cfg)
		require.Thatf(t, err == nil && built == r, "registry assembly: %v", err)
		if c := fake.Counts(); c != (drivertest.Counters{}) {
			t.Fatalf("assembly invoked the adapter: %+v", c)
		}
		s := newServer(t, cfg)
		require.That(t, s.backends == r && len(r.Instances()) == 1 && r.Instances()[0].Driver == fake, "injected registry replaced or augmented")
		if c := fake.Counts(); c != (drivertest.Counters{DiscoveryPages: c.DiscoveryPages}) {
			t.Fatalf("startup did more than metadata discovery: %+v", c)
		}
	})
}
