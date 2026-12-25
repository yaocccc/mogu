package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/secure/securetest"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/version"
)

func TestVersionWithoutHomeOrDaemon(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv(proto.EnvStateDir, "")
	t.Setenv(proto.EnvURL, "not-a-websocket-url")

	var out, stderr bytes.Buffer
	err := run([]string{"--version"}, &out, &stderr)
	want := fmt.Sprintf("mogu %s (protocol %d)\n", version.Build(), proto.Version)
	require.Thatf(t, err == nil && out.String() == want && stderr.Len() == 0, "version: stdout=%q, stderr=%q, err=%v; want stdout=%q", out.String(), stderr.String(), err, want)
}

func TestCheckDoesNotOpenSession(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := securetest.Accept(w, r, "mogu_dev_mainCheckCredential0001")
		if e != nil {
			return
		}
		defer c.CloseNow()
		var f proto.Frame
		if securetest.Read(r.Context(), c, &f) != nil {
			return
		}
		if f.Method != proto.MethodDaemonInfo {
			t.Errorf("unexpected method %s", f.Method)
			return
		}
		securetest.Write(r.Context(), c, proto.Frame{ID: f.ID, Result: []byte(fmt.Sprintf(`{"protocol":%d,"hostname":"fixture"}`, proto.Version))})
		if securetest.Read(r.Context(), c, &f) == nil {
			t.Errorf("unexpected second method %s", f.Method)
		}
	}))
	defer srv.Close()
	var out, log bytes.Buffer
	e := run([]string{"--url", "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws", "--token", "mogu_dev_mainCheckCredential0001", "--check"}, &out, &log)
	require.That(t, e == nil && strings.Contains(out.String(), `"hostname":"fixture"`), e, out.String())
}
func TestUnavailableFailsBeforeTerminal(t *testing.T) {
	t.Setenv(proto.EnvURL, "")
	t.Setenv(proto.EnvToken, "")
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	state := t.TempDir()
	t.Setenv(proto.EnvStateDir, state)
	expect := func(want string) {
		t.Helper()
		for _, args := range [][]string{nil, {"--check"}} {
			var out bytes.Buffer
			err := run(args, &out, &out)
			require.That(t, err != nil && strings.Contains(err.Error(), want) && out.Len() == 0, args, err, out.String())
		}
	}
	// Without a preference the client locale decides the language.
	t.Setenv("LANG", "zh_CN.UTF-8")
	expect("请先在另一个终端启动 mogud")
	t.Setenv("LANG", "en_US.UTF-8")
	expect("start mogud in another terminal first")
	// A saved preference wins over the locale.
	require.NoError(t, os.WriteFile(filepath.Join(state, "tui.json"), []byte(`{"language":"zh"}`), 0600))
	expect("请先在另一个终端启动 mogud")
}

func TestFallbackNoticeTranslatesErrNotRunning(t *testing.T) {
	t.Setenv(proto.EnvURL, "")
	t.Setenv(proto.EnvToken, "")
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	state := t.TempDir()
	t.Setenv(proto.EnvStateDir, state)
	// Remembered remote daemon without saved pairing falls back to local discovery.
	require.NoError(t, config.SaveLastDaemon("wss://offline.example/ws", false))

	t.Setenv("LANG", "zh_CN.UTF-8")
	var out bytes.Buffer
	err := run(nil, &out, &out)
	require.Thatf(t, err != nil &&
		strings.Contains(err.Error(), "无法恢复上次连接的 daemon") &&
		strings.Contains(err.Error(), "请先在另一个终端启动 mogud") &&
		!strings.Contains(err.Error(), "mogud is not running"), "zh fallback err: %v", err)

	t.Setenv("LANG", "en_US.UTF-8")
	err = run(nil, &out, &out)
	require.Thatf(t, err != nil &&
		strings.Contains(err.Error(), "Could not restore the last daemon") &&
		strings.Contains(err.Error(), "start mogud in another terminal first"), "en fallback err: %v", err)
}
