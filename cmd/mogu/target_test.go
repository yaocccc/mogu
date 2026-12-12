package main

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
)

func TestRemoteTransportPolicy(t *testing.T) {
	t.Setenv(proto.EnvStateDir, t.TempDir())
	for addr, want := range map[string]bool{
		"wss://mogu.example/ws":     true,
		"wss://mogu.example/a/ws":   true,
		"ws://127.0.0.1:9000/ws":    true,
		"ws://[::1]:9000/ws":        true,
		"ws://localhost:9000/ws":    true,
		"ws://192.168.1.2:8765/ws":  true,
		"ws://10.0.0.5/ws":          true,
		"ws://8.8.8.8:8765/ws":      false,
		"ws://172.32.0.1:8765/ws":   false,
		"ws://mogu.example/ws":      false,
		"http://127.0.0.1/ws":       false,
		"wss://u:p@mogu.example/ws": false,
		"wss://mogu.example/ws?x=1": false,
		"ws://127.0.0.1.example/ws": false,
	} {
		if got := remoteTransportAllowed(addr); got != want {
			t.Errorf("%s: %v, want %v", addr, got, want)
		}
	}
}

// Remote credentials: flag, then environment, then the one saved for exactly
// that address; only paired device credentials are ever sent.
func TestResolveTargetCredentials(t *testing.T) {
	state := t.TempDir()
	t.Setenv(proto.EnvStateDir, state)
	t.Setenv(proto.EnvURL, "")
	t.Setenv(proto.EnvToken, "")
	const addr = "wss://mogu.example/ws"
	// The private token of a local daemon is never a remote credential.
	if err := endpoint.Write(state, proto.Endpoint{URL: "ws://127.0.0.1:8765/ws", Token: "private", Socket: "/x/daemon.sock"}); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveTarget("ws://127.0.0.1:8765/ws", ""); err != errRemoteToken {
		t.Fatalf("explicit local URL without credential: %v", err)
	}
	if _, err := resolveTarget(addr, "private"); err != errRemoteToken {
		t.Fatalf("unpaired token accepted: %v", err)
	}
	if _, err := resolveTarget("ws://mogu.example/ws", "mogu_dev_a"); err != errRemoteTransport {
		t.Fatalf("plain ws to a remote host: %v", err)
	}
	t.Setenv(proto.EnvToken, "master-from-env")
	if _, err := resolveTarget(addr, ""); err != errRemoteToken {
		t.Fatalf("environment master accepted: %v", err)
	}
	t.Setenv(proto.EnvToken, "")
	if err := config.AddVerifiedDaemon(addr, "", "mogu_dev_saved", true); err != nil {
		t.Fatal(err)
	}
	if r, err := resolveTarget(addr, ""); err != nil || r.Token != "mogu_dev_saved" || r.Local {
		t.Fatalf("saved credential: %+v %v", r, err)
	}
	if _, err := resolveTarget("wss://other.example/ws", ""); err != errRemoteToken {
		t.Fatalf("saved credential sent to another address: %v", err)
	}
	if r, err := resolveTarget(addr, "mogu_dev_flag"); err != nil || r.Token != "mogu_dev_flag" {
		t.Fatalf("flag credential: %+v %v", r, err)
	}
	if r, err := resolveTarget("", ""); err != nil || !r.Local || r.Token != "private" {
		t.Fatalf("local: %+v %v", r, err)
	}
}

// --check reaches the local daemon only through its private socket; a
// record without one fails closed and never touches TCP.
func TestCheckUsesPrivateSocket(t *testing.T) {
	var tcpHits atomic.Int32
	trap := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { tcpHits.Add(1) }))
	defer trap.Close()
	public := "ws" + strings.TrimPrefix(trap.URL, "http") + "/ws"
	dir, err := os.MkdirTemp("", "mogu-sock")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "daemon.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private" {
			http.Error(w, "bad token", 401)
			return
		}
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		defer c.CloseNow()
		var f proto.Frame
		if wsjson.Read(r.Context(), c, &f) == nil {
			wsjson.Write(r.Context(), c, proto.Frame{ID: f.ID, Result: []byte(fmt.Sprintf(`{"protocol":%d,"hostname":"local-fixture"}`, proto.Version))})
		}
		c.Read(r.Context())
	})}
	go srv.Serve(l)
	defer srv.Close()
	state := t.TempDir()
	t.Setenv(proto.EnvStateDir, state)
	t.Setenv(proto.EnvURL, "")
	t.Setenv(proto.EnvToken, "")
	t.Setenv("HTTP_PROXY", trap.URL)
	if err = endpoint.Write(state, proto.Endpoint{URL: public, Token: "private", Socket: socket}); err != nil {
		t.Fatal(err)
	}
	const remembered = "wss://remembered.example/ws"
	if err = config.SaveLastDaemon(remembered, false); err != nil {
		t.Fatal(err)
	}
	var out, log bytes.Buffer
	if err = run([]string{"--check"}, &out, &log); err != nil || !strings.Contains(out.String(), "local-fixture") {
		t.Fatal(err, out.String())
	}
	if got, err := config.LastDaemon(); err != nil || got != remembered {
		t.Fatalf("--check changed the preference: %q %v", got, err)
	}
	if err = endpoint.Write(state, proto.Endpoint{URL: public, Token: "private"}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err = run([]string{"--check"}, &out, &log); err == nil || !strings.Contains(err.Error(), client.ErrNoLocalSocket.Error()) {
		t.Fatalf("record without socket: %v", err)
	}
	if tcpHits.Load() != 0 {
		t.Fatal("the private token reached TCP")
	}
}

// A ws:// address on a private IPv4 network is allowed without any list:
// any RFC 1918 literal and port, never a name or a public address.
func TestRemoteTransportPrivateNetwork(t *testing.T) {
	t.Setenv(proto.EnvStateDir, t.TempDir())
	for addr, want := range map[string]bool{
		"ws://192.168.31.141:8888/ws":     true,
		"ws://192.168.31.142:8765/ws":     true,
		"ws://172.20.0.3/ws":              true,
		"ws://u@192.168.31.141:8888/ws":   false,
		"ws://192.168.31.141:8888/ws?x=1": false,
		"ws://box.lan:8888/ws":            false,
		"ws://100.64.0.1:8888/ws":         false,
	} {
		if got := remoteTransportAllowed(addr); got != want {
			t.Errorf("%s: %v, want %v", addr, got, want)
		}
	}
	if _, err := resolveTarget("ws://192.168.31.141:8888/ws", "mogu_dev_a"); err == errRemoteTransport {
		t.Fatal("private address refused")
	}
}
