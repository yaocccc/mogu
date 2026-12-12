package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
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
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if entries := backendEntries(Config{}); len(entries) != 1 || entries[0].ID != "pi" {
		t.Fatal("unexpected opt-in", entries)
	}
	if entries := backendEntries(cfg); len(entries) != 2 || entries[1].ID != "codex" || entries[1].Bin != bin {
		t.Fatal(entries)
	}
	for _, root := range []string{os.Getenv("CODEX_HOME"), "relative"} {
		t.Setenv("CODEX_HOME", root)
		r, err := configuredBackends(cfg)
		if err != nil || len(r.Instances()) != 1 || r.Instances()[0].ID != "pi" {
			t.Fatal(r, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "absent")); !os.IsNotExist(err) {
		t.Fatal("created a Codex home", err)
	}
	for _, explicit := range [][]BackendConfig{{}, {{ID: "other", Driver: "pi", Enabled: true}}} {
		cfg.BackendConfigs = explicit
		r, err := configuredBackends(cfg)
		if err != nil || len(r.Instances()) != len(explicit) {
			t.Fatal(r, err)
		}
	}
}

func TestAutoBackendPrivateCodexHome(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("CODEX_HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{AutoBackends: true, AgentDir: t.TempDir(), Pi: filepath.Join(dir, "absent")}
	r, err := configureBackends(&cfg)
	if err != nil || cfg.DefaultBackend != "pi" {
		t.Fatal("unexpected default", cfg.DefaultBackend, err)
	}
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
		if err != nil {
			t.Fatal(err)
		}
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
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("PI_BIN", bin)
		if err := os.WriteFile(filepath.Join(cfg.AgentDir, "models.json"), []byte(`{"providers":{"p":{"models":[{"id":"m","name":"Test"}]}}}`), 0600); err != nil {
			t.Fatal(err)
		}
		s := newServer(t, cfg)
		i, err := s.backends.Writer("pi")
		if err != nil || i.Kind != "pi" || len(s.backends.Instances()) != 1 {
			t.Fatalf("default registry: %v, %v", i, err)
		}
		got, err := i.Driver.Models(t.Context(), cfg.Cwd)
		if err != nil || len(got) != 1 || got[0] != (driver.Model{Provider: "p", ID: "m", Name: "Test"}) {
			t.Fatalf("preview: %v, %v", got, err)
		}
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
		if !ok || i.Driver == nil || i.HealthReason == "" {
			t.Fatalf("unavailable instance: %v", i)
		}
	})
	t.Run("explicit registry has no implicit Pi", func(t *testing.T) {
		fake := drivertest.New(drivertest.Config{})
		r, err := driver.NewRegistry(driver.Instance{ID: "only", Kind: "fake", Driver: fake, Health: driver.Ready})
		if err != nil {
			t.Fatal(err)
		}
		cfg := config(t)
		cfg.Backends = r
		built, err := configuredBackends(cfg)
		if err != nil || built != r {
			t.Fatalf("registry assembly: %v", err)
		}
		if c := fake.Counts(); c != (drivertest.Counters{}) {
			t.Fatalf("assembly invoked the adapter: %+v", c)
		}
		s := newServer(t, cfg)
		if s.backends != r || len(r.Instances()) != 1 || r.Instances()[0].Driver != fake {
			t.Fatal("injected registry replaced or augmented")
		}
		if c := fake.Counts(); c != (drivertest.Counters{DiscoveryPages: c.DiscoveryPages}) {
			t.Fatalf("startup did more than metadata discovery: %+v", c)
		}
	})
}
