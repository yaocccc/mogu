//go:build linux

package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// daemonHome isolates HOME and the state directory; it returns the state
// directory (created private, as mogud would).
func daemonHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	state := filepath.Join(home, "state")
	require.NoError(t, os.Mkdir(state, 0o700))
	t.Setenv("HOME", home)
	t.Setenv(proto.EnvStateDir, state)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv(proto.EnvToken, "")
	return state
}

// startDaemon runs mogud with args until the test ends and returns its
// discovery record and output.
func startDaemon(t *testing.T, state string, args ...string) (proto.Endpoint, *bytes.Buffer) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	out := &bytes.Buffer{}
	go func() { finished <- run(ctx, append(args, "--cwd", filepath.Dir(state)), out, io.Discard) }()
	t.Cleanup(func() {
		cancel()
		if err := <-finished; err != nil {
			t.Error(err)
		}
	})
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		e, err := endpoint.Read(state)
		if err == nil {
			return e, out
		}
		select {
		case err := <-finished:
			finished <- err
			t.Fatalf("mogud exited: %v", err)
		default:
		}
		require.That(t, !time.Now().After(deadline), err)
	}
}

func health(t *testing.T, wsURL string) {
	t.Helper()
	resp, err := http.Get("http" + strings.TrimSuffix(strings.TrimPrefix(wsURL, "ws"), proto.WSPath) + proto.HealthPath)
	require.NoError(t, err)
	resp.Body.Close()
	require.Thatf(t, resp.StatusCode == 200, "%s: HTTP %d", wsURL, resp.StatusCode)
}

// Several listen addresses: all are served by the same handler and listed
// in the discovery record; url is the first loopback one.
func TestListenSeveralAddresses(t *testing.T) {
	state := daemonHome(t)
	listen := "127.0.0.2:0, 127.0.0.1:0"
	private := privateHostIPv4(t)
	if private != "" {
		listen = private + ":0," + listen
	}
	e, out := startDaemon(t, state, "--listen", listen)
	want := 2
	if private != "" {
		want = 3
	}
	require.Thatf(t, len(e.URLs) == want && e.URL == e.URLs[want-2] && strings.HasPrefix(e.URL, "ws://127.0.0.2:"), "record url=%s urls=%v", e.URL, e.URLs)
	for _, u := range e.URLs {
		health(t, u)
		require.Thatf(t, strings.Contains(out.String(), "Listen:  "+u), "output lacks %s:\n%s", u, out)
	}
	require.Thatf(t, len(e.WebURLs) == 0 && strings.Contains(out.String(), "WebUI:   disabled"), "default webui:\n%s", out)
	require.Thatf(t, (private != "") == strings.Contains(out.String(), "ws:// on a private network address"), "private note (private=%q):\n%s", private, out)
	require.Thatf(t, private == "" || strings.HasPrefix(e.URLs[0], "ws://"+private+":"), "private listener %v", e.URLs)
	require.Thatf(t, !strings.Contains(out.String(), "pluginHttpProxy"), "proxy note without the setting:\n%s", out)
}

// mogud.json's pluginHttpProxy is validated, reaches the daemon and is
// announced at startup, because it moves the destination check to the proxy.
func TestPluginHTTPProxySetting(t *testing.T) {
	state := daemonHome(t)
	write := func(value string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(state, proto.DaemonConfigFile), []byte(`{"pluginHttpProxy":"`+value+`"}`), 0o600))
	}
	for _, bad := range []string{"127.0.0.1:7890", "ftp://127.0.0.1:7890", "http://127.0.0.1", "http://user:secret-pw@127.0.0.1:7890", "http://127.0.0.1:7890/?k=secret-pw"} {
		write(bad)
		_, err := daemon.LoadConfig(state)
		require.Thatf(t, err != nil && strings.Contains(err.Error(), "must be an http") && !strings.Contains(err.Error(), "secret-pw"), "%q: %v", bad, err)
	}
	write("socks5://127.0.0.1:1080")
	e, out := startDaemon(t, state, "--listen", "127.0.0.1:0")
	health(t, e.URL)
	require.Thatf(t, strings.Contains(out.String(), "plugin HTTP requests use the proxy at 127.0.0.1:1080 (pluginHttpProxy)"), "output lacks the proxy note:\n%s", out)
}

// privateHostIPv4 returns a private IPv4 address of this host, or "" (the
// private listener part of a test is then skipped).
func privateHostIPv4(t *testing.T) string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
			return n.IP.To4().String()
		}
	}
	t.Log("no private IPv4 address on this host: private listener not tested")
	return ""
}

// One address that cannot be bound stops the daemon; the others are closed
// and no discovery record is published.
func TestListenFailureClosesAll(t *testing.T) {
	state := daemonHome(t)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer busy.Close()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	freeAddr := free.Addr().String()
	free.Close()
	err = run(t.Context(), []string{"--listen", freeAddr + "," + busy.Addr().String()}, io.Discard, io.Discard)
	require.That(t, err != nil, "started with a busy address")
	if _, err := endpoint.Read(state); err == nil {
		t.Fatal("discovery record published")
	}
	// The first address was released.
	l, err := net.Listen("tcp", freeAddr)
	require.Thatf(t, err == nil, "first listener not closed: %v", err)
	l.Close()
	for _, bad := range []string{"0.0.0.0:0", "127.0.0.1:0,8.8.8.8:0", "devbox:0"} {
		err := run(t.Context(), []string{"--listen", bad}, io.Discard, io.Discard)
		require.Thatf(t, err != nil && strings.Contains(err.Error(), "loopback"), "%s: %v", bad, err)
	}
}

// mogud.json: listen applies without --listen; --listen wins over it.
func TestConfigListen(t *testing.T) {
	state := daemonHome(t)
	writeConfigFile(t, state, `{"listen": "127.0.0.3:0,127.0.0.4:0"}`)
	e, _ := startDaemon(t, state)
	require.Thatf(t, len(e.URLs) == 2 && strings.HasPrefix(e.URLs[0], "ws://127.0.0.3:") && strings.HasPrefix(e.URLs[1], "ws://127.0.0.4:"), "config listen %v", e.URLs)

	state = daemonHome(t)
	writeConfigFile(t, state, `{"listen": ["127.0.0.3:0"]}`)
	e, _ = startDaemon(t, state, "--listen", "127.0.0.5:0")
	require.Thatf(t, len(e.URLs) == 1 && strings.HasPrefix(e.URLs[0], "ws://127.0.0.5:"), "flag listen %v", e.URLs)

	// A bad listen in the file names the file.
	state = daemonHome(t)
	writeConfigFile(t, state, `{"listen": ["0.0.0.0:0"]}`)
	err := run(t.Context(), nil, io.Discard, io.Discard)
	require.Thatf(t, err != nil && strings.Contains(err.Error(), proto.DaemonConfigFile), "bad config listen: %v", err)
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	if c, err := daemon.LoadConfig(dir); err != nil || len(c.Listen) != 0 || c.PublicURL != "" {
		t.Fatalf("missing file: %+v %v", c, err)
	}
	writeConfigFile(t, dir, `{"listen":["127.0.0.1:1","10.0.0.2:1"],"publicUrl":"ws://10.0.0.2:1/ws","webUrl":"http://10.0.0.2:8080/"}`)
	c, err := daemon.LoadConfig(dir)
	require.Thatf(t, err == nil && slices.Equal(c.Listen, []string{"127.0.0.1:1", "10.0.0.2:1"}) && c.PublicURL == "ws://10.0.0.2:1/ws" && c.WebURL == "http://10.0.0.2:8080/", "config %+v %v", c, err)
	for name, data := range map[string]string{
		"unknown field": `{"listen":"127.0.0.1:1","token":"x"}`,
		"bad listen":    `{"listen":1}`,
		"trailing":      `{} {}`,
		"malformed":     `{`,
		"empty":         ``,
	} {
		writeConfigFile(t, dir, data)
		if _, err := daemon.LoadConfig(dir); err == nil || !strings.Contains(err.Error(), proto.DaemonConfigFile) {
			t.Errorf("%s: %v", name, err)
		}
	}
	path := filepath.Join(dir, proto.DaemonConfigFile)
	writeConfigFile(t, dir, `{}`)
	require.NoError(t, os.Chmod(path, 0o666))
	if _, err := daemon.LoadConfig(dir); err == nil {
		t.Error("writable by others accepted")
	}
	os.Remove(path)
	target := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(target, []byte(`{}`), 0o600)
	require.NoError(t, os.Symlink(target, path))
	if _, err := daemon.LoadConfig(dir); err == nil {
		t.Error("symlink accepted")
	}
}

func makeStaticWebDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><title>Mogu</title>"), 0o644))
	return dir
}

func httpGetStatus(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestWebDirSamePortAndDedicatedPort(t *testing.T) {
	webDir := makeStaticWebDir(t)

	// 1. Default (disabled): / returns 404.
	state := daemonHome(t)
	e, _ := startDaemon(t, state, "--listen", "127.0.0.1:0")
	base := "http" + strings.TrimSuffix(strings.TrimPrefix(e.URL, "ws"), proto.WSPath)
	code, _ := httpGetStatus(t, base+"/")
	require.Thatf(t, code == http.StatusNotFound && len(e.WebURLs) == 0, "disabled: code=%d webURLs=%v", code, e.WebURLs)

	// 2. Same-port mode: --web-dir serves WebUI alongside /healthz on --listen.
	state = daemonHome(t)
	e, out := startDaemon(t, state, "--listen", "127.0.0.1:0", "--web-dir", webDir)
	health(t, e.URL)
	require.Thatf(t, len(e.WebURLs) == 1 && strings.Contains(out.String(), "WebUI:   "+e.WebURLs[0]+" (same port)"), "same-port: webURLs=%v\n%s", e.WebURLs, out)
	code, body := httpGetStatus(t, e.WebURLs[0])
	require.Thatf(t, code == http.StatusOK && strings.Contains(body, "<title>Mogu</title>"), "same-port GET /: %d", code)

	// 3. Dedicated-port mode: --web-listen serves only WebUI; --listen serves only WS/healthz.
	state = daemonHome(t)
	e, out = startDaemon(t, state, "--listen", "127.0.0.1:0", "--web-dir", webDir, "--web-listen", "127.0.0.1:0")
	health(t, e.URL)
	require.Thatf(t, len(e.WebURLs) == 1 && strings.Contains(out.String(), "WebUI:   "+e.WebURLs[0]) && !strings.Contains(out.String(), "(same port)"), "dedicated: webURLs=%v\n%s", e.WebURLs, out)
	daemonBase := "http" + strings.TrimSuffix(strings.TrimPrefix(e.URL, "ws"), proto.WSPath)
	code, _ = httpGetStatus(t, daemonBase+"/")
	require.Thatf(t, code == http.StatusNotFound, "daemon port served web in dedicated mode: %d", code)
	code, body = httpGetStatus(t, e.WebURLs[0])
	require.Thatf(t, code == http.StatusOK && strings.Contains(body, "<title>Mogu</title>"), "web port GET /: %d", code)
	code, _ = httpGetStatus(t, strings.TrimRight(e.WebURLs[0], "/")+proto.HealthPath)
	require.Thatf(t, code == http.StatusNotFound, "web port served /healthz: %d", code)

	// 4. Config & flag validation errors.
	state = daemonHome(t)
	err := run(t.Context(), []string{"--web-listen", "127.0.0.1:0"}, io.Discard, io.Discard)
	require.Thatf(t, err != nil && strings.Contains(err.Error(), "--web-dir"), "web-listen without web-dir: %v", err)
	err = run(t.Context(), []string{"--web-dir", t.TempDir()}, io.Discard, io.Discard)
	require.Thatf(t, err != nil && strings.Contains(err.Error(), "index.html"), "missing index.html: %v", err)
	writeConfigFile(t, state, `{"webDir":"relative/dir"}`)
	_, err = daemon.LoadConfig(state)
	require.Thatf(t, err != nil && strings.Contains(err.Error(), "webDir"), "relative webDir: %v", err)
	writeConfigFile(t, state, `{"webListen":["127.0.0.1:0"]}`)
	err = run(t.Context(), nil, io.Discard, io.Discard)
	require.Thatf(t, err != nil && strings.Contains(err.Error(), "webDir"), "config webListen without webDir: %v", err)
}
