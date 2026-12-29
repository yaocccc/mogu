//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/secure"
)

func TestListenAddresses(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:0": true, "[::1]:0": true, "localhost:0": true, "LOCALHOST:8765": true, "127.9.9.9:1": true,
		"192.168.1.5:8765": true, "10.0.0.1:1": true, "172.16.0.1:8888": true, "172.31.255.254:8888": true,
		"0.0.0.0:8765": false, ":8765": false, "[::]:8765": false, "devbox:8765": false, "bad": false,
		"8.8.8.8:8765": false, "172.32.0.1:1": false, "100.64.0.1:1": false, "169.254.1.1:1": false,
		"010.0.0.1:1": false, "[fd00::1]:1": false, "[::ffff:10.0.0.1]:1": false, "10.0.0.1:65536": false, "10.0.0.1:x": false,
	} {
		if err := checkListen(addr); (err == nil) != ok {
			t.Errorf("%s: %v", addr, err)
		}
	}
	got, err := parseListen(" 192.168.31.141:8888 , 10.147.83.2:8888,192.168.31.141:8888,", "127.0.0.1:8765")
	require.Thatf(t, err == nil && slices.Equal(got, []listenSpec{{addr: "192.168.31.141:8888"}, {addr: "10.147.83.2:8888"}, {addr: "127.0.0.1:8765"}}), "parsed %v %v", got, err)
	for _, bad := range []string{"", " , ", "127.0.0.1:1,0.0.0.0:2", "127.0.0.1:1,8.8.8.8:2", "127.0.0.1:1,devbox:2",
		"127.0.0.1:1,127.0.0.1:2,127.0.0.1:3,127.0.0.1:4,127.0.0.1:5,127.0.0.1:6,127.0.0.1:7,127.0.0.1:8,127.0.0.1:9"} {
		if _, err := parseListen(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(proto.EnvStateDir, filepath.Join(home, "state"))
	t.Setenv(proto.EnvToken, "")
	err = run(t.Context(), []string{"--listen", "0.0.0.0:0"}, io.Discard, io.Discard)
	require.Thatf(t, err != nil && strings.Contains(err.Error(), "loopback"), "non-loopback listen: %v", err)
	_, err = os.Stat(filepath.Join(home, "state", proto.EndpointFile))
	require.That(t, os.IsNotExist(err), "refused daemon published a discovery record")
}

func TestListenTrust(t *testing.T) {
	raw := "trust@192.168.10.20:8765,10.0.0.1:8765"
	want := []listenSpec{{addr: "192.168.10.20:8765", trust: true}, {addr: "10.0.0.1:8765"}}
	flags, err := parseListen(raw)
	require.NoError(t, err)
	require.Thatf(t, slices.Equal(flags, want), "explicit --listen: %+v", flags)
	got, defaults, err := configListen([]string{raw})
	require.NoError(t, err)
	require.Thatf(t, defaults && slices.Equal(got, append([]listenSpec{{addr: proto.DefaultListen}}, want...)), "private list: %+v", got)
	got, defaults, err = configListen([]string{raw, "[::1]:0"})
	require.NoError(t, err)
	require.Thatf(t, !defaults && slices.Equal(got, append(want, listenSpec{addr: "[::1]:0"})), "explicit loopback: %+v", got)
	for _, raw := range []string{
		"trust@localhost:8765", "trust@127.0.0.1:8765", "trust@8.8.8.8:8765", "trust@0.0.0.0:8765",
		"trust@trust@10.0.0.1:8765", "trust@10.0.0.1:8765,10.0.0.1:8765", "10.0.0.1:8765,trust@10.0.0.1:8765",
	} {
		if _, err := parseListen(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestPrivateSocketFile(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	path := filepath.Join(dir, proto.LocalSocketFile)
	// A regular file (or anything not a socket) is never removed.
	require.NoError(t, os.WriteFile(path, []byte("keep"), 0600))
	if _, _, err := listenPrivateSocket(dir); err == nil {
		t.Fatal("replaced a regular file")
	}
	b, _ := os.ReadFile(path)
	require.That(t, string(b) == "keep", "regular file changed")
	os.Remove(path)
	// A stale socket of a crashed daemon (the caller holds the lock) is replaced.
	stale, err := net.Listen("unix", path)
	require.NoError(t, err)
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	stale.Close()
	l, got, err := listenPrivateSocket(dir)
	require.That(t, err == nil && got == path, got, err)
	st, err := os.Lstat(path)
	require.Thatf(t, err == nil && st.Mode()&os.ModeSocket != 0 && st.Mode().Perm() == 0600, "socket mode %v %v", st.Mode(), err)
	l.Close()
	_, err = os.Lstat(path)
	require.That(t, os.IsNotExist(err), "socket not removed on close")
	long := filepath.Join(dir, strings.Repeat("d", 120))
	_, _, err = listenPrivateSocket(long)
	require.Thatf(t, err != nil && strings.Contains(err.Error(), "too long"), "long path: %v", err)
}

// socketClient dials the daemon's private socket.
func socketClient(socket string) *http.Client {
	var d net.Dialer
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return d.DialContext(ctx, "unix", socket)
	}}}
}

// End to end: the host opens a window, a device presents the invite, both
// see the same check code, and only "mogud pair approve CODE" releases the
// credential. The private token is never printed or usable over TCP.
func TestPairCommandsEndToEnd(t *testing.T) {
	home, err := os.MkdirTemp("", "mogud-pair")
	require.NoError(t, err)
	defer os.RemoveAll(home)
	state := filepath.Join(home, "state")
	t.Setenv("HOME", home)
	t.Setenv(proto.EnvStateDir, state)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv(proto.EnvToken, "")
	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan error, 1)
	var daemonOut bytes.Buffer
	go func() {
		finished <- run(ctx, []string{"--listen", "127.0.0.1:0", "--cwd", home}, &daemonOut, io.Discard)
	}()
	defer func() { cancel(); <-finished }()
	var e proto.Endpoint
	for deadline := time.Now().Add(3 * time.Second); ; {
		if e, err = endpoint.Read(state); err == nil {
			break
		}
		require.That(t, !time.Now().After(deadline), err)
		time.Sleep(5 * time.Millisecond)
	}
	require.Thatf(t, e.Socket == filepath.Join(state, proto.LocalSocketFile), "socket %q", e.Socket)
	if st, err := os.Lstat(e.Socket); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("socket not owner-only")
	}
	pair := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(t.Context(), append([]string{"pair"}, args...), &out, io.Discard)
		return out.String(), err
	}
	// The private token is refused over TCP and accepted on the socket.
	if _, resp, err := websocket.Dial(t.Context(), e.URL, &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + e.Token}},
		Subprotocols: []string{proto.WSSubprotocol, proto.RPCSubprotocol},
	}); err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatal("private token accepted over TCP")
	}
	c, _, err := websocket.Dial(t.Context(), "ws://localhost/ws", &websocket.DialOptions{
		HTTPClient:   socketClient(e.Socket),
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + e.Token}},
		Subprotocols: []string{proto.RPCSubprotocol},
	})
	require.That(t, err == nil, "private socket:", err)
	c.CloseNow()
	if out, err := pair("status"); err != nil || !strings.Contains(out, "State: idle") {
		t.Fatal(out, err)
	}
	if _, err := pair("approve", "12345x"); err == nil {
		t.Fatal("malformed check accepted")
	}
	out, err := pair("open")
	m := regexp.MustCompile(`Invite code: (\S+)`).FindStringSubmatch(out)
	require.That(t, err == nil && m != nil, out, err)
	// The device side.
	ws, _, err := websocket.Dial(t.Context(), strings.TrimSuffix(e.URL, proto.WSPath)+proto.PairPath, &websocket.DialOptions{Subprotocols: []string{proto.WSSubprotocol}})
	require.NoError(t, err)
	defer ws.CloseNow()
	dev, err := secure.PairClient(t.Context(), ws, m[1], 4096)
	require.NoError(t, err)
	read := func() proto.PairReply {
		t.Helper()
		_, b, err := dev.Read(t.Context())
		var r proto.PairReply
		require.That(t, err == nil && json.Unmarshal(b, &r) == nil, err)
		return r
	}
	b, _ := json.Marshal(proto.PairRequest{Invite: m[1], Label: "laptop\x1b[2J\u202e"})
	require.NoError(t, dev.Write(t.Context(), websocket.MessageText, b))
	pending := read()
	require.Thatf(t, pending.State == proto.PairPending && len(pending.Check) == 6, "%+v", pending)
	out, err = pair("status")
	require.Thatf(t, err == nil && strings.Contains(out, "Check code: "+pending.Check) && strings.Contains(out, "laptop") && !strings.ContainsAny(out, "\x1b\u202e"), "status %q %v", out, err)
	wrong := "000000"
	if pending.Check == wrong {
		wrong = "111111"
	}
	_, err = pair("approve", wrong)
	require.That(t, err != nil, "wrong check approved")
	out, err = pair("approve", pending.Check)
	require.That(t, err == nil, out, err)
	approved := read()
	require.Thatf(t, approved.State == proto.PairApproved && strings.HasPrefix(approved.Credential, proto.DeviceCredentialPrefix), "%+v", approved)
	out, err = pair("list")
	require.That(t, err == nil && strings.Contains(out, approved.DeviceID), out, err)
	out, err = pair("revoke", approved.DeviceID)
	require.That(t, err == nil, out, err)
	out, _ = pair("list")
	require.That(t, strings.Contains(out, "No paired devices"), out)
	all := daemonOut.String()
	require.That(t, !strings.Contains(all, e.Token) && !strings.Contains(all, approved.Credential), "daemon printed a credential")
	// Without a running daemon the commands say so.
	if err = run(t.Context(), []string{"pair", "status", "--state-dir", t.TempDir()}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "private socket") {
		t.Fatalf("no daemon: %v", err)
	}
}

func TestPairHelpExitsZero(t *testing.T) {
	for _, args := range [][]string{
		{"pair", "-h"},
		{"pair", "-help"},
		{"pair", "--help"},
		{"pair", "open", "--help"},
		{"pair", "status", "-h"},
	} {
		var out, stderr bytes.Buffer
		err := run(t.Context(), args, &out, &stderr)
		require.Thatf(t, err == nil && out.Len() == 0 && strings.Contains(stderr.String(), pairUsage), "%v: err=%v out=%q stderr=%q", args, err, out.String(), stderr.String())
	}
}
