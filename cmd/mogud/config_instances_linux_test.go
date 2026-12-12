//go:build linux

package main

import (
	"encoding/json"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"os"
	"path/filepath"
	"testing"
)

func TestMultiBackendCLIOnlyCodex(t *testing.T) {
	state := daemonHome(t)
	bad := filepath.Join(filepath.Dir(state), "invalid-pi-root")
	require.NoError(t, os.Symlink(bad, bad))
	t.Setenv("PI_CODING_AGENT_DIR", bad)
	t.Setenv("CODEX_HOME", filepath.Join(filepath.Dir(state), "empty-codex-home"))
	require.NoError(t, os.WriteFile(filepath.Join(state, proto.DaemonConfigFile), []byte(`{"backends":[{"id":"cx","driver":"codex","enabled":true}]}`), 0600))
	e, _ := startDaemon(t, state, "--listen", "127.0.0.1:0", "--no-plan-usage")
	require.That(t, e.AgentDir == "", "advertised a disabled Pi root", e.AgentDir)
	health(t, e.URL)
	if _, err := os.Stat(os.Getenv("CODEX_HOME")); !os.IsNotExist(err) {
		t.Fatal("created native store", err)
	}
}
func TestMultiBackendCLIOverridesInstance(t *testing.T) {
	state := daemonHome(t)
	home := filepath.Dir(state)
	cfg := map[string]any{"backends": []map[string]any{{"id": "p", "driver": "pi", "root": filepath.Join(home, "from-config"), "enabled": true}}}
	data, err := json.Marshal(cfg)
	require.NoError(t, err)
	if err = os.WriteFile(filepath.Join(state, proto.DaemonConfigFile), data, 0600); err != nil {
		t.Fatal(err)
	}
	forced := filepath.Join(home, "explicit")
	e, _ := startDaemon(t, state, "--agent-dir", forced, "--listen", "127.0.0.1:0", "--no-plan-usage")
	require.That(t, e.AgentDir == forced, "flag ignored", e.AgentDir)
	health(t, e.URL)
}
