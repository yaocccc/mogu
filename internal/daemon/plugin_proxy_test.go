package daemon

import (
	"bufio"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/plugin/notify"
	"github.com/yaocccc/mogu/internal/require"
)

// The daemon's PluginHTTPProxy reaches the plugin host: a plugin's POST is
// handed to that proxy by name instead of being resolved and dialed here.
func TestPluginHTTPProxyCarriesPluginPosts(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	lines := make(chan string, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			lines <- strings.TrimSpace(line)
			io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
			c.Close()
		}
	}()
	dir := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "plugins"), 0700))
	// The reserved .invalid name never resolves, so a direct request cannot
	// leave this host either.
	src := `return {id="relay", description="Test", onLoad=function(m)
		m.on("turn.completed", function(e)
			if e.payload then m.http.post("https://hook.invalid/notify", {json={ok=true}}) end
		end, {payload=true})
	end}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugins", relayID+".lua"), []byte(src), 0600))
	cfg := Config{Token: "test", StateDir: dir, BackendConfigs: []BackendConfig{}, Plugins: []string{relayID}, PluginHTTPProxy: "http://" + ln.Addr().String()}
	s, err := New(cfg)
	require.NoError(t, err)
	defer s.Close()
	require.That(t, s.PluginHTTPProxy() == ln.Addr().String(), s.PluginHTTPProxy())
	m := s.plugins.manager
	gen := m.NotificationGeneration()
	require.That(t, m.NotificationSubscribed(gen, "turn.completed"), "plugin did not subscribe")
	m.EmitNotice(gen, notify.Event{Event: "turn.completed"})
	select {
	case line := <-lines:
		require.That(t, line == "CONNECT hook.invalid:443 HTTP/1.1", line)
	case <-time.After(5 * time.Second):
		t.Fatal("the proxy received no request")
	}

	// An unusable value stops the daemon without quoting it.
	cfg.StateDir, cfg.Plugins, cfg.PluginHTTPProxy = "", nil, "http://user:secret-pw@127.0.0.1:7890"
	bad, err := New(cfg)
	if err == nil {
		bad.Close()
	}
	require.That(t, err != nil && strings.Contains(err.Error(), "pluginHttpProxy") && !strings.Contains(err.Error(), "secret-pw"), err)
}
