package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestConfiguredBackendCeilings(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fake")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0700))
	primary := t.TempDir()
	cfg := Config{BackendConfigs: []BackendConfig{
		{ID: "disabled", Driver: "pi"},
		{ID: "native", Driver: "codex", Enabled: true, Root: t.TempDir(), Bin: bin},
		{ID: "first", Driver: "pi", Enabled: true, Root: primary, Bin: bin},
		{ID: "pi", Driver: "pi", Enabled: true, Root: t.TempDir(), Bin: bin},
	}}
	r, err := configureBackends(&cfg)
	require.NoError(t, err)
	_, disabled := r.Lookup("disabled")
	require.That(t, !disabled && cfg.DefaultBackend == "native" && cfg.AgentDir == primary && cfg.Pi == bin, "wrong default or primary Pi")

	controller := driver.Capabilities{SetModel: true, SetThinking: true, Images: true, Steer: true}
	native := controller
	controller.RequireAppliedSelection, controller.SharedSpeed = true, true
	controller.Fork, controller.Compact, controller.CompactInstructions = true, true, true
	controller.Commands, controller.CompactInPlace, controller.WorkerTranscript, controller.LiveRename = true, true, true, true
	controller.Dequeue, controller.FollowUp = true, true
	native.Approval, native.Fork, native.Compact = true, true, true
	for id, want := range map[string]driver.Capabilities{"native": native, "first": controller, "pi": controller} {
		i, err := r.Writer(id)
		require.NoError(t, err)
		if i.Capabilities != want {
			t.Errorf("%s: got %+v, want %+v", id, i.Capabilities, want)
		}
	}

	t.Run("implicit Pi is direct", func(t *testing.T) {
		cfg := Config{Pi: bin, AgentDir: t.TempDir()}
		r, err := configureBackends(&cfg)
		require.NoError(t, err)
		i, err := r.Writer(cfg.DefaultBackend)
		require.NoError(t, err)
		require.That(t, i.ID == "pi" && i.Capabilities == controller, i.ID, i.Capabilities)
	})

	t.Run("injected adapters retain explicit and absent declarations", func(t *testing.T) {
		first, _ := r.Lookup("first")
		native, _ := r.Lookup("native")
		want := driver.Capabilities{Steer: true}
		first.Capabilities, native.Capabilities = want, driver.Capabilities{}
		injected, err := driver.NewRegistry(first, native)
		require.NoError(t, err)
		built, err := configureBackends(&Config{Backends: injected})
		require.NoError(t, err)
		first, err = built.Writer("first")
		require.NoError(t, err)
		native, err = built.Writer("native")
		require.NoError(t, err)
		require.That(t, built == injected && first.Capabilities == want && native.Capabilities == (driver.Capabilities{}), first.Capabilities, native.Capabilities)
	})
}
