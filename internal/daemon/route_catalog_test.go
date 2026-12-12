package daemon

import (
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/require"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMultiBackendRouteCatalogInstances(t *testing.T) {
	root := t.TempDir()
	entries := []BackendConfig{}
	for _, id := range []string{"a", "b"} {
		dir := filepath.Join(root, id)
		require.NoError(t, os.Mkdir(dir, 0700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "models-store.json"), []byte(`{"p":{"models":[{"id":"id/same","name":"shared","thinkingLevelMap":{"high":"high"},"input":["text","image"]}]}}`), 0600))
		entries = append(entries, BackendConfig{ID: id, Name: "Pi", Driver: "pi", Root: dir, Bin: filepath.Join(root, "absent"), Enabled: true})
	}
	var ids []string
	for range 2 {
		cfg := Config{BackendConfigs: entries}
		r, err := configureBackends(&cfg)
		require.NoError(t, err)
		require.That(t, cfg.DefaultBackend == "a" && cfg.AgentDir == entries[0].Root, cfg.DefaultBackend, cfg.AgentDir)
		dir, err := (&Server{backends: r}).catalogFor(t.Context(), root, "", nil, "")
		rows := dir.rows
		require.That(t, err == nil && len(rows) == 2, rows, err)
		if rows[0].BackendName == rows[1].BackendName || rows[0].RouteID == rows[1].RouteID || rows[0].Provider != "p" || rows[0].Available || rows[0].Reason == "" || !rows[0].Images || !slices.Contains(rows[0].Thinking, "high") || strings.Contains(rows[0].RouteID, root) {
			t.Fatal(rows)
		}
		pair := []string{rows[0].RouteID, rows[1].RouteID}
		require.That(t, ids == nil || slices.Equal(pair, ids), "unstable ids")
		ids = pair
	}
	if _, err := os.Stat(filepath.Join(entries[0].Root, "sessions")); !os.IsNotExist(err) {
		t.Fatal("preview created a store", err)
	}
	a := drivertest.New(drivertest.Config{Models: []driver.Model{{ID: "same"}, {ID: "same"}}})
	r, _ := driver.NewRegistry(driver.Instance{ID: "dup", Kind: "fake", Driver: a, Health: driver.Ready})
	if _, err := (&Server{backends: r}).catalogFor(t.Context(), root, "", nil, ""); err == nil {
		t.Fatal("duplicate route accepted")
	}
}
func TestMultiBackendConfiguration(t *testing.T) {
	root := t.TempDir()
	p := BackendConfig{ID: "one", Driver: "pi", Root: root, Enabled: true}
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(root, alias))
	b := p
	b.ID = "two"
	b.Root = alias
	for _, cfg := range []Config{{BackendConfigs: []BackendConfig{p, p}}, {BackendConfigs: []BackendConfig{p, b}}, {BackendConfigs: []BackendConfig{{ID: "x", Driver: "weird"}}}, {BackendConfigs: []BackendConfig{}, DefaultBackend: "pi"}, {HandoffBytes: -1}, {HandoffBytes: 17 << 20}, {BackendConfigs: []BackendConfig{{ID: "x", Driver: "pi", Bin: "./local"}}}} {
		if _, err := configureBackends(&cfg); err == nil {
			t.Fatal("accepted invalid config")
		}
	}
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(root, "bad"))
	require.NoError(t, os.Symlink(filepath.Join(root, "bad"), filepath.Join(root, "bad")))
	cfg := Config{BackendConfigs: []BackendConfig{{ID: "off", Driver: "pi", Enabled: false}, {ID: "cx", Driver: "codex", Enabled: true, Root: filepath.Join(root, "cx")}}}
	r, err := configureBackends(&cfg)
	require.That(t, err == nil && cfg.DefaultBackend == "cx" && cfg.AgentDir == "" && len(r.Instances()) == 1, cfg, err)
	if _, err = r.Writer("cx"); err == nil {
		t.Fatal("missing Codex store must not authorize a writer")
	}
	if _, err := os.Stat(filepath.Join(root, "cx")); !os.IsNotExist(err) {
		t.Fatal("touched codex store", err)
	}
}
