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
	t.Setenv("PI_BIN", filepath.Join(t.TempDir(), "absent"))
	primary := t.TempDir()
	agyRoot := filepath.Join(t.TempDir(), ".gemini", "antigravity-cli")
	require.NoError(t, os.MkdirAll(filepath.Join(agyRoot, "conversations"), 0700))
	cfg := Config{BackendConfigs: []BackendConfig{
		{ID: "disabled", Driver: "pi"},
		{ID: "native", Driver: "codex", Enabled: true, Root: t.TempDir(), Bin: bin},
		{ID: "first", Driver: "pi", Enabled: true, Root: primary, Bin: bin},
		{ID: "pi", Driver: "pi", Enabled: true, Root: t.TempDir(), Bin: bin},
		{ID: "agy", Driver: "agy", Enabled: true, Root: agyRoot, Bin: bin},
	}}
	r, err := configureBackends(&cfg)
	require.NoError(t, err)
	_, disabled := r.Lookup("disabled")
	require.That(t, !disabled && len(r.Instances()) == 4 && r.Instances()[0].ID == "native" && cfg.fileRoot == primary, "wrong enabled instance order or primary Pi")

	controller := driver.Capabilities{SetThinking: true, Images: true, Steer: true}
	native := controller
	controller.RequireVerifiedSettings = true
	controller.Fork, controller.Compact, controller.CompactInstructions = true, true, true
	controller.Commands = true
	agy := driver.Capabilities{SetThinking: true, Images: true, Steer: true, RemoteModelCatalog: true, RequireVerifiedSettings: true}
	native.Fork, native.Compact = true, true
	for id, want := range map[string]driver.Capabilities{"native": native, "first": controller, "pi": controller, "agy": agy} {
		i, err := r.Writer(id)
		require.NoError(t, err)
		if i.Capabilities != want {
			t.Errorf("%s: got %+v, want %+v", id, i.Capabilities, want)
		}
	}

	t.Run("implicit Pi is direct", func(t *testing.T) {
		cfg := Config{BackendOverrides: map[string]BackendOverride{"pi": {Bin: bin, Root: t.TempDir()}}}
		r, err := configureBackends(&cfg)
		require.NoError(t, err)
		i, err := r.Writer("pi")
		require.NoError(t, err)
		require.That(t, i.ID == "pi" && i.Capabilities == controller, i.ID, i.Capabilities)
	})

	t.Run("embedded stores have no authority", func(t *testing.T) {
		first, _ := r.Lookup("first")
		native, _ := r.Lookup("native")
		files, deleter := fileStore(first.Driver), deletionStore(native.Driver)
		require.That(t, files != nil && deleter != nil, "native storage authority missing")
		wrappedFile := struct {
			nativeFileStore
		}{files}
		wrappedDelete := struct {
			driver.Driver
			nativeDeleter
		}{native.Driver, deleter}
		require.That(t, fileStore(wrappedFile) == nil && deletionStore(wrappedDelete) == nil, "wrapper gained native authority")
	})

	t.Run("injected adapters retain explicit and absent declarations", func(t *testing.T) {
		first, _ := r.Lookup("first")
		native, _ := r.Lookup("native")
		want := driver.Capabilities{Steer: true}
		first.Capabilities, native.Capabilities = want, driver.Capabilities{}
		injected, err := driver.NewRegistry(first, native)
		require.NoError(t, err)
		cfg := Config{Backends: injected}
		built, err := configureBackends(&cfg)
		require.NoError(t, err)
		require.That(t, cfg.fileRoot == primary, "missing injected primary file store")
		first, err = built.Writer("first")
		require.NoError(t, err)
		native, err = built.Writer("native")
		require.NoError(t, err)
		require.That(t, built == injected && first.Capabilities == want && native.Capabilities == (driver.Capabilities{}), first.Capabilities, native.Capabilities)
	})
}
