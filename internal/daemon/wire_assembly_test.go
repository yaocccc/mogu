//go:build linux

package daemon_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend/codex"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/protocol"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func newWirePi(t *testing.T, agentDir, bin string, args ...string) *pi.Driver {
	t.Helper()
	d, err := pi.New(pi.Config{AgentDir: agentDir, Bin: bin, Args: args})
	require.NoError(t, err)
	return d
}

func newWireCodex(t *testing.T, home, bin string) *codex.Driver {
	t.Helper()
	d, err := codex.New(codex.Config{Home: home, Bin: bin})
	require.NoError(t, err)
	return d
}

func piEventMessage(body string) string {
	return protocol.EventPrefix + body
}

func piEventNotice(t *testing.T, body string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"type": "extension_ui_request", "method": "notify", "message": piEventMessage(body)})
	require.NoError(t, err)
	return string(raw)
}

func codexStreamConfig(t *testing.T, script string) (daemon.Config, string, *codex.Driver) {
	t.Helper()
	root := wireTestRoot(t)
	home, cx, cwd := filepath.Join(root, "home"), filepath.Join(root, "cx"), filepath.Join(root, "work")
	for _, p := range []string{home, cx, cwd} {
		require.NoError(t, os.Mkdir(p, 0700))
	}
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", cx)
	bin := fixtureScript(t, script)
	d := newWireCodex(t, cx, bin)
	cfg := daemon.Config{Token: "secret", StateDir: filepath.Join(root, "state"), Cwd: cwd, NoPlanUsage: true}
	return cfg, cx, d
}

func codexPiTransferConfig(t *testing.T) (daemon.Config, string) {
	t.Helper()
	root, agent, cx := mixedBackendDirs(t, "pi")
	bin, cb := handoffPeerScripts(t)
	writeTransferModels(t, agent, 65536)
	cd := newWireCodex(t, cx, cb)
	pd := newWirePi(t, agent, bin)
	// Use the controller, not the primary Pi alias: this peer has no
	// session header until its first non-handled prompt.
	type deferredPi struct{ *pi.Driver }
	caps := driver.Capabilities{SetModel: true, Steer: true}
	reg, err := driver.NewRegistry(
		driver.Instance{ID: "cx", Kind: "codex", Health: driver.Ready, Driver: cd, Capabilities: caps},
		driver.Instance{ID: "pi", Kind: "pi", Health: driver.Ready, Driver: deferredPi{pd}, Capabilities: caps},
	)
	require.NoError(t, err)
	return daemon.Config{Token: "secret", Cwd: root, StateDir: root + "/state", Backends: reg, NoPlanUsage: true}, pd.StorageRoot()
}

func setupMetadataHandoff(t *testing.T) (fixture, *pi.Driver, *pi.Driver) {
	t.Helper()
	var src, dst *pi.Driver
	f := setupWith(t, "testdata/handoff_pi.py", func(c *daemon.Config) {
		c.NoPlanUsage = true
		c.StateDir = c.Cwd + "/state"
		source := c.BackendConfigs[0]
		c.BackendConfigs = nil
		targetDir := c.Cwd + "/other-pi"
		for _, dir := range []string{source.Root, targetDir} {
			require.NoError(t, os.MkdirAll(dir, 0700))
			writeTransferModels(t, dir, 65536)
		}
		src = newWirePi(t, source.Root, source.Bin)
		dst = newWirePi(t, targetDir, source.Bin, "--fixture-reserved")
		var err error
		c.Backends, err = driver.NewRegistry(driver.Instance{ID: "pi", Kind: "pi", Driver: src, Health: driver.Ready, Capabilities: driver.Capabilities{SetModel: true, LiveRename: true}}, driver.Instance{ID: "other", Kind: "pi", Driver: dst, Health: driver.Ready, Capabilities: driver.Capabilities{SetModel: true}})
		require.NoError(t, err)
	})
	return f, src, dst
}

// Use the controller path for the independent Pi writer. Only the unwrapped
// *pi.Driver registers the daemon's direct Pi store in an injected registry.
type crashControllerPi struct {
	*pi.Driver
	hit        func(string)
	beforeBind func(driver.NativeKey)
}

func (d *crashControllerPi) Open(ctx context.Context, r driver.OpenRequest) (driver.Binding, error) {
	if r.Resume == nil {
		d.hit("creation_reserved")
	}
	return d.Driver.Open(ctx, r)
}

func (d *crashControllerPi) CreatedLease(k driver.NativeKey, cwd, path string) (string, error) {
	tag, err := d.Driver.CreatedLease(k, cwd, path)
	if err == nil {
		d.hit("identity_before_bind")
		if d.beforeBind != nil {
			d.beforeBind(k)
		}
	}
	return tag, err
}
