//go:build linux

package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Signal only our test child. The existing connection must see both the
// initial registration and a command-list replacement without reconnecting.
func TestPluginSIGHUP(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	require.NoError(t, os.MkdirAll(filepath.Join(state, "plugins"), 0700))
	code := `return {id="demo", description="Test", onLoad=function(m) m.command("hello",function(ctx) end) end}`
	require.NoError(t, os.WriteFile(filepath.Join(state, "plugins", "demo.lua"), []byte(code), 0600))
	file := filepath.Join(state, proto.DaemonConfigFile)
	require.NoError(t, os.WriteFile(file, []byte(`{"plugins":["demo"],"planUsage":true}`), 0600))
	t.Setenv("MOGU_DAEMON_TEST_PROCESS", "yes")
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, "agent"))
	t.Setenv(proto.EnvStateDir, state)
	t.Setenv(proto.EnvToken, "")
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	require.NoError(t, err)
	t.Setenv("PI_BIN", bin)
	exe, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestSignalHelper$")
	cmd.Dir = home
	require.NoError(t, cmd.Start())
	defer func() {
		cmd.Process.Signal(syscall.SIGTERM)
		require.NoError(t, cmd.Wait())
	}()
	var e proto.Endpoint
	for {
		e, err = endpoint.Read(state)
		if err == nil {
			break
		}
		require.NoError(t, ctx.Err())
		time.Sleep(5 * time.Millisecond)
	}
	c, _, err := websocket.Dial(ctx, "ws://localhost/ws", &websocket.DialOptions{
		HTTPClient:   socketClient(e.Socket),
		HTTPHeader:   map[string][]string{"Authorization": {"Bearer " + e.Token}},
		Subprotocols: []string{proto.RPCSubprotocol},
	})
	require.NoError(t, err)
	defer c.CloseNow()
	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(`{"id":1,"method":"daemon.info"}`)))
	var usageChanged bool
	for {
		_, b, err := c.Read(ctx)
		require.NoError(t, err)
		var f proto.Frame
		require.NoError(t, json.Unmarshal(b, &f))
		if f.ID == 1 {
			var info proto.DaemonInfo
			require.NoError(t, json.Unmarshal(f.Result, &info))
			require.That(t, slices.Equal(info.PluginCommands, []string{"demo.hello"}), info.PluginCommands)
			require.That(t, info.PluginSummaries != nil && len(info.PluginSummaries) == 0, info.PluginSummaries)
			require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(`{"id":2,"method":"usage.settings"}`)))
		}
		if f.ID == 2 {
			var settings proto.UsageSettings
			require.NoError(t, json.Unmarshal(f.Result, &settings))
			require.That(t, settings.Available && settings.Enabled && settings.Sources != nil, settings)
			require.NoError(t, os.WriteFile(file, []byte(`{"plugins":[],"planUsage":false}`), 0600))
			require.NoError(t, cmd.Process.Signal(syscall.SIGHUP))
		}
		if f.Event == proto.EventUsageSettingsChanged {
			usageChanged = true
		}
		if f.Event == proto.EventPluginCommandsChanged {
			var list proto.PluginCommands
			require.NoError(t, json.Unmarshal(f.Data, &list))
			require.That(t, list.Commands != nil && len(list.Commands) == 0, list)
			require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(`{"id":3,"method":"usage.settings"}`)))
		}
		if f.ID == 3 {
			var settings proto.UsageSettings
			require.NoError(t, json.Unmarshal(f.Result, &settings))
			require.That(t, usageChanged && settings.Available && !settings.Enabled && settings.Sources != nil, settings)
			return
		}
	}
}
