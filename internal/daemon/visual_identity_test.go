package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// Regression baseline for unified backend visual identity:
// 1. mogud.json backends[].short must be accepted and validated.
// 2. daemon.info must publish per-instance backends presentation metadata.
// 3. Explicit short overrides terminal Short without changing Logo.
func TestBackendVisualIdentityConfigAndDaemonInfoRegression(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	require.NoError(t, os.MkdirAll(stateDir, 0o700))

	piRoot := filepath.Join(dir, "pi-root")
	cx1Root := filepath.Join(dir, "cx1-root")
	cx2Root := filepath.Join(dir, "cx2-root")
	agyRoot := filepath.Join(dir, "agy-root")
	for _, p := range []string{piRoot, cx1Root, cx2Root, agyRoot} {
		require.NoError(t, os.MkdirAll(p, 0o700))
	}

	cfgPath := filepath.Join(stateDir, proto.DaemonConfigFile)
	cfgJSON, err := json.Marshal(map[string]any{
		"backends": []map[string]any{
			{"id": "pi", "driver": "pi", "root": piRoot, "enabled": true},
			{"id": "codex-work", "driver": "codex", "short": "C1", "root": cx1Root, "enabled": true},
			{"id": "codex-home", "driver": "codex", "short": "C2", "root": cx2Root, "enabled": true},
			{"id": "agy", "driver": "agy", "root": agyRoot, "enabled": true},
		},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cfgPath, cfgJSON, 0o600))

	fc, err := daemon.LoadConfig(stateDir)
	require.NoError(t, err)
	require.That(t, len(fc.Backends) == 4, fc.Backends)
	require.That(t, fc.Backends[1].Root == cx1Root && fc.Backends[2].Root == cx2Root, fc.Backends)

	f, srv := fixture{}.listen(t, daemon.Config{
		Token:          "secret",
		StateDir:       stateDir,
		Cwd:            dir,
		NoPlanUsage:    true,
		BackendConfigs: fc.Backends,
	})
	defer func() { _ = f.s.Close(); srv.Close() }()

	w := f.connect(t)
	raw := callResult[json.RawMessage](w, proto.MethodDaemonInfo, nil)
	var wire struct {
		Backends map[string]view.BackendIdentity `json:"backends"`
	}
	require.NoError(t, json.Unmarshal(raw, &wire))
	require.That(t, len(wire.Backends) == 4, string(raw))
	require.That(t, wire.Backends["pi"].Short == "π" && wire.Backends["pi"].Logo == "block-monogram", wire.Backends["pi"])
	require.That(t, wire.Backends["codex-work"].Short == "C1" && wire.Backends["codex-work"].Logo == "hex-knot", wire.Backends["codex-work"])
	require.That(t, wire.Backends["codex-home"].Short == "C2" && wire.Backends["codex-home"].Logo == "hex-knot", wire.Backends["codex-home"])
	require.That(t, wire.Backends["agy"].Short == "△" && wire.Backends["agy"].Logo == "rising-arch", wire.Backends["agy"])
	// Presentation metadata must not leak storage roots, credentials, or raw config.
	bJSON, err := json.Marshal(wire.Backends)
	require.NoError(t, err)
	for _, private := range []string{piRoot, cx1Root, cx2Root, agyRoot, "secret", "bin", "root"} {
		require.Thatf(t, !strings.Contains(string(bJSON), private), "private data leaked into daemon.info.backends: %s", bJSON)
	}
}

func TestBackendShortValidation(t *testing.T) {
	t.Parallel()
	valid := []string{"", "π", "❯", "△", "✦", "✳", "C1", "C12", "dev", "★", "中", "中1", "a-1"}
	for _, s := range valid {
		t.Run("valid_"+s, func(t *testing.T) {
			dir := t.TempDir()
			raw, err := json.Marshal(map[string]any{
				"backends": []map[string]any{{"id": "pi", "driver": "pi", "short": s, "enabled": true}},
			})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(dir, proto.DaemonConfigFile), raw, 0o600))
			fc, err := daemon.LoadConfig(dir)
			require.NoError(t, err)
			require.That(t, fc.Backends[0].Short == s, fc.Backends[0])
		})
	}

	invalid := []struct {
		name, value, wantSub string
	}{
		{"over_width_ascii", "ABCD", "display columns"},
		{"over_width_cjk", "中文", "display columns"},
		{"over_width_mixed", "中12", "display columns"},
		{"ansi_escape", "\x1b[31mC1\x1b[0m", "ANSI"},
		{"newline", "C\n1", "single-line"},
		{"carriage_return", "C\r1", "single-line"},
		{"line_sep", "C\u20281", "single-line"},
		{"control_nul", "C\x001", "control"},
		{"control_bel", "C\x071", "control"},
		{"control_c1_csi", "\u009b31m", "control"},
		{"tab", "C\t1", "control"},
		{"space_only", " ", "whitespace"},
		{"space_inside", "C 1", "whitespace"},
		{"leading_space", " C1", "whitespace"},
		{"zwsp", "C\u200b1", "invisible"},
		{"zwj", "C\u200d1", "invisible"},
		{"bidi_override", "\u202eC1", "invisible"},
		{"bom", "\ufeffC1", "invisible"},
		{"variation_selector", "★\ufe0f", "invisible"},
		{"braille_blank", "\u2800", "invisible"},
		{"hangul_filler", "\u3164", "invisible"},
		{"leading_combining", "\u0301a", "combining"},
		{"too_many_bytes", "a" + strings.Repeat("\u0301", 10), "UTF-8 bytes"},
	}
	for _, tc := range invalid {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			dir := t.TempDir()
			// Must be rejected even on disabled entries.
			raw, err := json.Marshal(map[string]any{
				"backends": []map[string]any{{"id": "cx", "driver": "codex", "short": tc.value, "enabled": false}},
			})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(dir, proto.DaemonConfigFile), raw, 0o600))
			_, err = daemon.LoadConfig(dir)
			require.Thatf(t, err != nil && strings.Contains(err.Error(), "backends[0].short") && strings.Contains(err.Error(), tc.wantSub),
				"LoadConfig(%q) = %v, want error mentioning %q", tc.value, err, tc.wantSub)

			// Programmatic daemon.New must reject the same invalid short too.
			_, err = daemon.New(daemon.Config{
				Token: "secret",
				Cwd:   dir,
				BackendConfigs: []daemon.BackendConfig{
					{ID: "cx", Driver: "codex", Short: tc.value, Enabled: false},
				},
			})
			require.Thatf(t, err != nil && strings.Contains(err.Error(), "backends[0].short"),
				"daemon.New(%q) = %v", tc.value, err)
		})
	}
}

func TestBackendShortPreservedAcrossConfigRewrites(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	require.NoError(t, os.MkdirAll(filepath.Join(stateDir, "plugins"), 0o700))
	writeExamplePlugin(t, stateDir)
	const pluginSrc = `return {id="example", description="Test", onLoad=function(m) end}`
	require.NoError(t, os.WriteFile(filepath.Join(stateDir, "plugins", "example.lua"), []byte(pluginSrc), 0o600))

	piRoot := filepath.Join(dir, "pi-root")
	cxRoot := filepath.Join(dir, "cx-root")
	require.NoError(t, os.MkdirAll(piRoot, 0o700))
	require.NoError(t, os.MkdirAll(cxRoot, 0o700))

	cfgPath := filepath.Join(stateDir, proto.DaemonConfigFile)
	cfgData, err := json.MarshalIndent(map[string]any{
		"planUsage": false,
		"plugins":   []string{},
		"backends": []map[string]any{
			{"id": "pi", "driver": "pi", "short": "P1", "enabled": true, "root": piRoot},
			{"id": "codex-work", "driver": "codex", "short": "C1", "enabled": true, "root": cxRoot},
		},
	}, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cfgPath, append(cfgData, '\n'), 0o600))

	fc, err := daemon.LoadConfig(stateDir)
	require.NoError(t, err)
	f, srv := fixture{}.listen(t, daemon.Config{
		Token:          "secret",
		StateDir:       stateDir,
		Cwd:            dir,
		BackendConfigs: fc.Backends,
	})
	defer func() { _ = f.s.Close(); srv.Close() }()

	w := f.connect(t)
	callResult[proto.UsageSettings](w, proto.MethodUsageSetEnabled, proto.UsageSetEnabledParams{Enabled: true})
	callResult[proto.PluginList](w, proto.MethodPluginsSetEnabled, proto.PluginSetEnabledParams{ID: "example", Enabled: true})

	after, err := daemon.LoadConfig(stateDir)
	require.NoError(t, err)
	require.That(t, after.PlanUsage != nil && *after.PlanUsage, after)
	require.That(t, len(after.Backends) == 2 && after.Backends[0].Short == "P1" && after.Backends[1].Short == "C1", after.Backends)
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
	// Executables fail immediately if launched during discovery or daemon.info.
	script := "#!/bin/sh\necho launched >> " + marker + "\nexit 1\n"
	for _, name := range []string{"pi", "codex", "agy"} {
		require.NoError(t, os.WriteFile(filepath.Join(binDir, name), []byte(script), 0o700))
	}

	f, srv := fixture{}.listen(t, daemon.Config{
		Token:        "secret",
		Cwd:          base,
		AutoBackends: true,
		NoPlanUsage:  true,
	})
	defer func() { _ = f.s.Close(); srv.Close() }()

	w := f.connect(t)
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, info.Backends["pi"].Short == "π" && info.Backends["pi"].Logo == "block-monogram", info.Backends)
	require.That(t, info.Backends["codex"].Short == "❯" && info.Backends["codex"].Logo == "hex-knot", info.Backends)
	require.That(t, info.Backends["agy"].Short == "△" && info.Backends["agy"].Logo == "rising-arch", info.Backends)
	_, statErr := os.Stat(marker)
	require.That(t, errors.Is(statErr, os.ErrNotExist), "visual identity inspection started a backend process")
}

func TestQuotaExplicitShortPrecedenceAndLogoIndependence(t *testing.T) {
	t.Parallel()
	// Pi WITHOUT explicit short: default backend short ("π") must NOT override
	// source-specific quota Shorts ("❯" for Codex, "✳" for Claude).
	t.Run("default_backend_short_does_not_override_quota_short", func(t *testing.T) {
		t.Parallel()
		q := newFakeQuota(t)
		f := setupUsage(t, q, 10*time.Millisecond, nil)
		writeAuth(t, f.agent, loggedIn("FAKE-CX-ACCESS", "FAKE-CL-ACCESS"))
		w := f.connect(t)
		plans(w)
		got := usageEvents(w, 2)[1].Plans
		byItem := map[string]view.PlanQuota{}
		for _, p := range got {
			byItem[p.Item] = p
		}
		require.That(t, byItem["codex"].Short == "❯" && byItem["codex"].Logo == "hex-knot", byItem["codex"])
		require.That(t, byItem["claude"].Short == "✳" && byItem["claude"].Logo == "starburst", byItem["claude"])
		require.That(t, byItem["claude.model.opus-31m"].Short == "✳" && byItem["claude.model.opus-31m"].Logo == "starburst", byItem["claude.model.opus-31m"])
	})

	// Pi WITH explicit short="P1": overrides terminal Short for Pi's quotas while
	// preserving each source's Logo, stable Item, Label, and WindowMinutes.
	t.Run("explicit_short_overrides_quota_short_and_preserves_logo", func(t *testing.T) {
		t.Parallel()
		q := newFakeQuota(t)
		dir := t.TempDir()
		agent := filepath.Join(dir, "pi-agent")
		state := filepath.Join(dir, "state")
		require.NoError(t, os.MkdirAll(agent, 0o700))
		require.NoError(t, os.MkdirAll(state, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(state, proto.DaemonConfigFile), []byte(`{"planUsage":true}`), 0o600))
		writeAuth(t, agent, loggedIn("FAKE-CX-ACCESS", "FAKE-CL-ACCESS"))

		cfg := daemon.Config{
			Token:    "secret",
			StateDir: state,
			Cwd:      dir,
			BackendConfigs: []daemon.BackendConfig{
				{ID: "pi-work", Driver: "pi", Name: "Pi Work", Short: "P1", Enabled: true, Root: agent},
			},
		}
		daemon.SetConfigUsage(&cfg, q, 10*time.Millisecond)
		f, srv := fixture{}.listen(t, cfg)
		defer func() { _ = f.s.Close(); srv.Close() }()

		w := f.connect(t)
		plans(w)
		var got []view.PlanQuota
		eventually(t, func() bool {
			got = plans(w)
			return len(got) == 4
		})
		byItem := map[string]view.PlanQuota{}
		for _, p := range got {
			byItem[p.Item] = p
		}
		require.That(t, byItem["codex"].InstanceID == "pi-work" && byItem["codex"].Short == "P1" && byItem["codex"].Logo == "hex-knot" && byItem["codex"].Label == "Codex" && byItem["codex"].WindowMinutes == 10080, byItem["codex"])
		require.That(t, byItem["codex.credits"].Short == "" && byItem["codex.credits"].Logo == "hex-knot", byItem["codex.credits"])
		require.That(t, byItem["claude"].InstanceID == "pi-work" && byItem["claude"].Short == "P1" && byItem["claude"].Logo == "starburst" && byItem["claude"].Label == "Claude" && byItem["claude"].WindowMinutes == 10080, byItem["claude"])
		require.That(t, byItem["claude.model.opus-31m"].Short == "P1" && byItem["claude.model.opus-31m"].Logo == "starburst", byItem["claude.model.opus-31m"])

		// Footer meters propagate both explicit Short and source-specific Logo.
		var footer *view.PluginFooter
		eventually(t, func() bool {
			footer = callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).PluginFooter
			return footer != nil && len(footer.Meters) == 3
		})
		require.That(t, footer.Meters[0].Short == "P1" && footer.Meters[0].Logo == "hex-knot", footer.Meters[0])
		require.That(t, footer.Meters[1].Short == "P1" && footer.Meters[1].Logo == "starburst", footer.Meters[1])
		require.That(t, footer.Meters[2].Short == "P1" && footer.Meters[2].Logo == "starburst", footer.Meters[2])
	})
}

type fakeQuotaDriver struct {
	driver.Driver
	provider string
	plans    []driver.PlanQuota
}

func (fakeQuotaDriver) Namespace() string          { return "" }
func (f fakeQuotaDriver) UsageProviders() []string { return []string{f.provider} }
func (f fakeQuotaDriver) UsageFor(_ context.Context, p string) ([]driver.PlanQuota, error) {
	if p != f.provider {
		return nil, driver.ErrUnknownUsageProvider
	}
	return f.plans, nil
}

func TestMultiInstanceQuotaDistinctShortsSameLogo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	require.NoError(t, os.MkdirAll(state, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(state, proto.DaemonConfigFile), []byte(`{"planUsage":true}`), 0o600))
	reg, err := driver.NewRegistry(
		driver.Instance{
			ID: "codex-work", Kind: "codex", Label: "Codex Work", Short: "C1", ShortConfigured: true, Logo: "hex-knot",
			Health: driver.Ready,
			Driver: fakeQuotaDriver{provider: "openai-codex", plans: []driver.PlanQuota{
				{Provider: "openai-codex", Item: "codex.secondary", Label: "Codex 7d", Short: "❯", Logo: "hex-knot", WindowMinutes: 10080, RemainingPercent: new(32.0)},
			}},
		},
		driver.Instance{
			ID: "codex-home", Kind: "codex", Label: "Codex Home", Short: "C2", ShortConfigured: true, Logo: "hex-knot",
			Health: driver.Ready,
			Driver: fakeQuotaDriver{provider: "openai-codex", plans: []driver.PlanQuota{
				{Provider: "openai-codex", Item: "codex.secondary", Label: "Codex 7d", Short: "❯", Logo: "hex-knot", WindowMinutes: 10080, RemainingPercent: new(96.0)},
			}},
		},
	)
	require.NoError(t, err)
	cfg := daemon.Config{
		Token:    "secret",
		StateDir: state,
		Cwd:      state,
		Backends: reg,
	}
	daemon.SetConfigUsage(&cfg, nil, 10*time.Millisecond)
	f, srv := fixture{}.listen(t, cfg)
	defer func() { _ = f.s.Close(); srv.Close() }()

	w := f.connect(t)
	var footer *view.PluginFooter
	eventually(t, func() bool {
		footer = callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil).PluginFooter
		return footer != nil && len(footer.Meters) == 2
	})
	require.That(t, footer.Meters[0].Short == "C1" && footer.Meters[0].Logo == "hex-knot" && footer.Meters[0].Label == "codex-work · Codex 7d", footer.Meters[0])
	require.That(t, footer.Meters[1].Short == "C2" && footer.Meters[1].Logo == "hex-knot" && footer.Meters[1].Label == "codex-home · Codex 7d", footer.Meters[1])
}
