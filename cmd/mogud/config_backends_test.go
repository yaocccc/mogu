package main

import (
	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIdleConfig(t *testing.T) {
	dir := t.TempDir()
	load := func(data string) daemon.FileConfig {
		t.Helper()
		if data != "" {
			require.NoError(t, os.WriteFile(filepath.Join(dir, proto.DaemonConfigFile), []byte(data), 0600))
		}
		c, err := daemon.LoadConfig(dir)
		require.NoError(t, err)
		return c
	}
	c := load("")
	require.That(t, time.Duration(c.IdleTimeout) == 2*time.Hour && c.MaxIdleInstances == 20 && time.Duration(c.MinIdleDuration) == time.Hour, c)
	c = load(`{"idleTimeout":"90m","maxIdleInstances":0,"minIdleDuration":"30s"}`)
	require.That(t, time.Duration(c.IdleTimeout) == 90*time.Minute && c.MaxIdleInstances == 0 && time.Duration(c.MinIdleDuration) == 30*time.Second, c)
	c = load(`{"idleTimeout":"0"}`)
	require.That(t, c.IdleTimeout == 0 && c.MaxIdleInstances == 20, c)
	for _, data := range []string{`{"idleTimeout":"2"}`, `{"idleTimeout":120}`, `{"maxIdleInstances":-1}`, `{"minIdleDuration":"-1h"}`} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, proto.DaemonConfigFile), []byte(data), 0600))
		_, err := daemon.LoadConfig(dir)
		require.That(t, err != nil, "accepted", data)
	}
}

func TestMultiBackendConfigStrict(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, proto.DaemonConfigFile)
	write := func(data string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	}
	for _, s := range []string{`{"backends":null}`, `{"backends":[],"Backends":[]}`, `{"backends":[{"id":"x","driver":"pi","env":{"PI_BIN":"x"}}]}`, `{"handoff":{"maxBytes":0}}`, `{"handoff":{"maxBytes":null}}`, `{"handoff":{"maxBytes":17000000}}`} {
		write(s)
		if _, err := daemon.LoadConfig(dir); err == nil {
			t.Error("accepted", s)
		}
	}
	write(`{"backends":[],"handoff":{"maxBytes":8192}}`)
	c, err := daemon.LoadConfig(dir)
	require.That(t, err == nil && c.Backends != nil && len(c.Backends) == 0 && *c.Handoff.MaxBytes == 8192, c, err)
	// The removed notify section is an unknown key; webhook targets now live
	// in the webhook plugin's private configuration.
	for _, s := range []string{`{"notify":{}}`, `{"notify":{"webhook":{"url":"https://n.example/m","headers":{"Authorization":"Bearer x"}}}}`} {
		write(s)
		if _, err := daemon.LoadConfig(dir); err == nil {
			t.Error("accepted", s)
		}
	}
	write(`{"backends":[{"id":"cx","driver":"codex","enabled":true,"bin":"codex"}],"defaultBackend":"cx"}`)
	_, err = daemon.LoadConfig(dir)
	require.That(t, err != nil && strings.Contains(err.Error(), `unknown field "defaultBackend"`), "expected unknown field error", err)
	write(`{"backends":[{"id":"cx","driver":"codex","enabled":true,"bin":"codex"}]}`)
	c, err = daemon.LoadConfig(dir)
	require.That(t, err == nil && len(c.Backends) == 1 && c.Backends[0].ID == "cx" && c.Backends[0].Enabled, c, err)
}
