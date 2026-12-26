package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	t.Setenv("HOME", dir)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".gemini", "antigravity-cli"), 0700))
	t.Run("PI_BIN", func(t *testing.T) {
		bin := filepath.Join(dir, "fake-pi")
		require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0700))
		for _, value := range []string{"fake-pi", bin} {
			t.Setenv("PI_BIN", value)
			r, err := configureBackends(&Config{})
			require.NoError(t, err)
			_, err = r.Writer("pi")
			require.NoError(t, err)
		}
		t.Setenv("PI_BIN", "./bin/private-payload")
		_, err := configureBackends(&Config{})
		require.That(t, err != nil && strings.Contains(err.Error(), "bin:") && !strings.Contains(err.Error(), "private-payload"),
			"expected a redacted executable path error", err)
	})
	cfg := Config{AutoBackends: true}
	entries := backendEntries(cfg)
	require.That(t, len(entries) == 1 && entries[0].ID == "pi", entries)
	bin := filepath.Join(dir, "codex")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0700))
	entries = backendEntries(cfg)
	require.That(t, len(entries) == 2 && entries[1].ID == "codex" && entries[1].Bin == bin, entries)
	for _, root := range []string{os.Getenv("CODEX_HOME"), "relative"} {
		t.Setenv("CODEX_HOME", root)
		r, err := configureBackends(new(cfg))
		require.That(t, err == nil && len(r.Instances()) == 1 && r.Instances()[0].ID == "pi", r, err)
	}
	cfg.BackendOverrides = map[string]BackendOverride{"codex": {Root: t.TempDir()}}
	_, err := configureBackends(new(cfg))
	require.That(t, err != nil, "override enabled an undetected store")
	cfg.BackendOverrides = nil
	_, err = os.Stat(filepath.Join(dir, "absent"))
	require.That(t, os.IsNotExist(err), "created a Codex home", err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "agy"), []byte("#!/bin/sh\nexit 1\n"), 0700))
	entries = backendEntries(Config{})
	require.That(t, len(entries) == 1 && entries[0].ID == "pi", "unexpected opt-in", entries)
	t.Run("relative PATH", func(t *testing.T) {
		t.Chdir(dir)
		t.Setenv("PATH", ".")
		t.Setenv("GODEBUG", "execerrdot=0")
		require.That(t, len(backendEntries(cfg)) == 1, "relative PATH supplied an optional backend")
	})
	for _, explicit := range [][]BackendConfig{{}, {{ID: "other", Driver: "pi", Enabled: true}}} {
		cfg.BackendConfigs = explicit
		r, err := configureBackends(new(cfg))
		require.That(t, err == nil && len(r.Instances()) == len(explicit), r, err)
	}
}

func TestAutoDiscoveredBackendsGetDefaultIdentitiesWithoutStartup(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	binDir := filepath.Join(base, "bin")
	piDir := filepath.Join(home, ".pi", "agent")
	codexDir := filepath.Join(home, ".codex")
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	for _, p := range []string{binDir, piDir, codexDir, agyDir} {
		require.NoError(t, os.MkdirAll(p, 0o700))
	}
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", piDir)
	t.Setenv("CODEX_HOME", codexDir)
	t.Setenv("PATH", binDir)

	marker := filepath.Join(base, "started.log")
	// Inspect the actual discovery and projection functions before starting the
	// independent history scanner, which legitimately runs a metadata process.
	// TestBackendVisualIdentityConfigAndDaemonInfoRegression checks daemon.info.
	script := "#!/bin/sh\necho launched >> " + marker + "\nexit 1\n"
	for _, name := range []string{"pi", "codex", "agy"} {
		require.NoError(t, os.WriteFile(filepath.Join(binDir, name), []byte(script), 0o700))
	}

	reg, err := configureBackends(&Config{Cwd: base, AutoBackends: true, NoPlanUsage: true})
	require.NoError(t, err)
	ids := backendIdentities(reg)
	require.That(t, len(ids) == 3, ids)
	require.That(t, ids["pi"].Short == "π" && ids["pi"].Logo == "block-monogram", ids)
	require.That(t, ids["codex"].Short == "❯" && ids["codex"].Logo == "hex-knot", ids)
	require.That(t, ids["agy"].Short == "△" && ids["agy"].Logo == "rising-arch", ids)
	_, statErr := os.Stat(marker)
	require.That(t, errors.Is(statErr, os.ErrNotExist), "visual identity inspection started a backend process")
}

func TestAutoBackendPrivateCodexHome(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("CODEX_HOME", t.TempDir())
	require.NoError(t, os.WriteFile(filepath.Join(dir, "codex"), []byte("#!/bin/sh\nexit 1\n"), 0700))
	cfg := Config{AutoBackends: true, BackendOverrides: map[string]BackendOverride{
		"pi": {Root: t.TempDir(), Bin: filepath.Join(dir, "absent")},
	}}
	r, err := configureBackends(&cfg)
	require.NoError(t, err)
	require.That(t, len(r.Instances()) >= 2 && r.Instances()[0].ID == "pi", "unexpected discovery order")
	i, err := r.Writer("codex")
	require.That(t, err == nil && i.Kind == "codex", "missing native Codex adapter", err)
	cfg.BackendOverrides["codex"] = BackendOverride{Args: []string{"DO_NOT_PRINT"}}
	_, err = configureBackends(&cfg)
	require.That(t, err != nil && !strings.Contains(err.Error(), "DO_NOT_PRINT"), "unsupported arguments accepted or disclosed")
}

func TestPreviewExcludesImplicitStoreRoot(t *testing.T) {
	if !previewSupported {
		t.Skip("file preview unavailable")
	}
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	require.NoError(t, os.WriteFile(filepath.Join(root, "private.html"), []byte("<p>private"), 0600))
	_, err := readFilePreview(Config{}, root, "private.html")
	require.NoError(t, err)
	cfg := Config{BackendConfigs: []BackendConfig{{ID: "only", Driver: "codex", Enabled: true, Bin: filepath.Join(root, "absent")}}}
	_, err = configureBackends(&cfg)
	require.NoError(t, err)
	_, err = readFilePreview(cfg, root, "private.html")
	require.That(t, err != nil, "preview exposed the default store of an offline instance")
}

func TestMultiBackendServerRegistry(t *testing.T) {
	config := func(t *testing.T) Config {
		t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
		return Config{Token: "test", NoPlanUsage: true, StateDir: privateStateDir(t), Cwd: t.TempDir()}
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
		root := os.Getenv("PI_CODING_AGENT_DIR")
		require.NoError(t, os.WriteFile(filepath.Join(root, "models.json"), []byte(`{"providers":{"p":{"models":[{"id":"m","name":"Test"}]}}}`), 0600))
		s := newServer(t, cfg)
		i, err := s.backends.Writer("pi")
		require.Thatf(t, err == nil && i.Kind == "pi" && len(s.backends.Instances()) == 1, "default registry: %v, %v", i, err)
		got, err := i.Driver.Models(t.Context(), cfg.Cwd)
		require.Thatf(t, err == nil && len(got) == 1 && got[0].Model == (driver.Model{Provider: "p", ID: "m", Name: "Test"}), "preview: %v, %v", got, err)
		require.That(t, s.FileRoot() == root && s.info.AgentDir == root, "wrong primary file store")
		_, err = os.Lstat(filepath.Join(root, "sessions"))
		require.Thatf(t, errors.Is(err, os.ErrNotExist), "unexpected native sessions directory: %v", err)
	})
	t.Run("missing configured executable leaves read adapter available", func(t *testing.T) {
		cfg := config(t)
		cfg.BackendOverrides = map[string]BackendOverride{"pi": {Bin: filepath.Join(cfg.Cwd, "absent")}}
		s := newServer(t, cfg)
		_, err := s.backends.Writer("pi")
		require.Thatf(t, errors.Is(err, driver.ErrUnavailable), "writer: %v", err)
		i, ok := s.backends.Lookup("pi")
		require.Thatf(t, ok && i.Driver != nil && i.HealthReason != "", "unavailable instance: %v", i)
	})
	t.Run("disabled only", func(t *testing.T) {
		cfg := config(t)
		cfg.AutoBackends = true
		cfg.BackendConfigs = []BackendConfig{{ID: "off", Driver: "pi"}}
		s := newServer(t, cfg)
		require.That(t, len(s.backends.Instances()) == 0 && s.FileRoot() == "" && s.info.AgentDir == "", "disabled backend activated")
	})
	t.Run("explicit registry has no implicit Pi", func(t *testing.T) {
		fake := drivertest.New(drivertest.Config{})
		r, err := driver.NewRegistry(driver.Instance{ID: "only", Kind: "fake", Driver: fake, Health: driver.Ready})
		require.NoError(t, err)
		cfg := config(t)
		cfg.Backends = r
		built, err := configureBackends(new(cfg))
		require.Thatf(t, err == nil && built == r, "registry assembly: %v", err)
		c := fake.Counts()
		require.Thatf(t, c == (drivertest.Counters{}), "assembly invoked the adapter: %+v", c)
		s := newServer(t, cfg)
		require.That(t, s.backends == r && len(r.Instances()) == 1 && r.Instances()[0].Driver == fake, "injected registry replaced or augmented")
		require.That(t, s.FileRoot() == "" && s.info.AgentDir == "", "injected registry advertised a file store")
		c = fake.Counts()
		require.Thatf(t, c == (drivertest.Counters{DiscoveryPages: c.DiscoveryPages}), "startup did more than metadata discovery: %+v", c)
	})
}
