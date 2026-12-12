//go:build linux

package main

import (
	"encoding/json"
	"github.com/yaocccc/mogu/internal/proto"
	"os"
	"path/filepath"
	"testing"
)

func TestMultiBackendCLIOnlyCodex(t *testing.T) {
	state := daemonHome(t)
	bad := filepath.Join(filepath.Dir(state), "invalid-pi-root")
	if err := os.Symlink(bad, bad); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_CODING_AGENT_DIR", bad)
	t.Setenv("CODEX_HOME", filepath.Join(filepath.Dir(state), "empty-codex-home"))
	if err := os.WriteFile(filepath.Join(state, proto.DaemonConfigFile), []byte(`{"backends":[{"id":"cx","driver":"codex","enabled":true}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	e, _ := startDaemon(t, state, "--listen", "127.0.0.1:0", "--no-plan-usage")
	if e.AgentDir != "" {
		t.Fatal("advertised a disabled Pi root", e.AgentDir)
	}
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
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(state, proto.DaemonConfigFile), data, 0600); err != nil {
		t.Fatal(err)
	}
	forced := filepath.Join(home, "explicit")
	e, _ := startDaemon(t, state, "--agent-dir", forced, "--listen", "127.0.0.1:0", "--no-plan-usage")
	if e.AgentDir != forced {
		t.Fatal("flag ignored", e.AgentDir)
	}
	health(t, e.URL)
}
