//go:build linux

package main

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestBackendFlagsByInstance(t *testing.T) {
	flags := flag.NewFlagSet("mogud", flag.ContinueOnError)
	opts := backendFlags(flags)
	overrides := opts.overrides
	require.That(t, len(overrides) == 0, "implicit overrides", overrides)
	require.NoError(t, flags.Parse([]string{
		"--backend-bin", "one=first", "--backend-arg", "one=--model=x",
		"--backend-root", "two=/path with spaces", "--backend-arg=two=--offline",
		"--backend-bin=one=last", "--backend-arg", "one=value with spaces",
	}))
	require.NoError(t, opts.err)
	one, two := overrides["one"], overrides["two"]
	require.That(t, len(overrides) == 2 && one.Bin == "last" && one.Root == "" &&
		slices.Equal(one.Args, []string{"--model=x", "value with spaces"}) &&
		two.Bin == "" && two.Root == "/path with spaces" && slices.Equal(two.Args, []string{"--offline"}), overrides)
}

func TestBackendOverrideRequiresEnabledInstance(t *testing.T) {
	state := daemonHome(t)
	writeConfigFile(t, state, `{"backends":[{"id":"off","driver":"pi"},{"id":"custom","driver":"pi","enabled":true}]}`)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, args := range [][]string{
		{"--backend-bin", "pi=missing"}, {"--backend-root", "off=" + t.TempDir()},
		{"--backend-arg", "unknown=--no-extensions"},
		{"--backend-root", "custom=relative"}, {"--backend-bin", "custom=./relative"},
	} {
		err := run(ctx, append([]string{"--listen", "127.0.0.1:0", "--no-plan-usage"}, args...), io.Discard, io.Discard)
		require.Thatf(t, err != nil, "accepted %v", args)
	}
}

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
	_, err := os.Stat(os.Getenv("CODEX_HOME"))
	require.That(t, os.IsNotExist(err), "created native store", err)
}

func TestMultiBackendCLIOverridesInstance(t *testing.T) {
	state := daemonHome(t)
	home := filepath.Dir(state)
	cfg := map[string]any{"backends": []map[string]any{{"id": "p", "driver": "pi", "root": filepath.Join(home, "from-config"), "enabled": true}}}
	data, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(state, proto.DaemonConfigFile), data, 0600))
	forced := filepath.Join(home, "explicit=root")
	e, _ := startDaemon(t, state, "--backend-root", "p="+forced, "--listen", "127.0.0.1:0", "--no-plan-usage",
		"--backend-arg", "p=--model", "--backend-arg", "p=test/model", "--backend-arg=p=--no-extensions")
	require.That(t, e.AgentDir == forced, "flag ignored", e.AgentDir)
	health(t, e.URL)
}
