package client

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// unixServer serves h on a fresh Unix socket and returns its path.
func unixServer(t *testing.T, h http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "mogu-sock")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "daemon.sock")
	l, err := net.Listen("unix", path)
	require.NoError(t, err)
	srv := &http.Server{Handler: h}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return path
}

func TestDialLocalUsesOnlyTheSocket(t *testing.T) {
	var auth, path atomic.Value
	socket := unixServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		path.Store(r.URL.Path)
		if r.Header.Get("Sec-WebSocket-Protocol") != "mogu.rpc.v17" {
			t.Error("unexpected local protocol offer")
		}
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"mogu.rpc.v17"}})
		if err != nil {
			return
		}
		defer c.CloseNow()
		var f proto.Frame
		if wsjson.Read(r.Context(), c, &f) == nil {
			wsjson.Write(r.Context(), c, proto.Frame{ID: f.ID, Result: []byte(`true`)})
		}
		c.Read(r.Context())
	}))
	// A proxy and the public TCP address must both stay unused.
	var tcpHits atomic.Int32
	trap := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { tcpHits.Add(1) }))
	defer trap.Close()
	t.Setenv("HTTP_PROXY", trap.URL)
	t.Setenv("HTTPS_PROXY", trap.URL)
	t.Setenv("ALL_PROXY", trap.URL)
	public := "ws" + trap.URL[len("http"):] + "/prefix/ws"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, err := DialLocal(ctx, public, "private", socket)
	require.NoError(t, err)
	defer c.Close()
	var ok bool
	err = c.Call(ctx, "x", nil, &ok)
	require.That(t, err == nil && ok, err)
	require.Thatf(t, auth.Load() == "Bearer private" && path.Load() == proto.WSPath, "auth %v path %v", auth.Load(), path.Load())
	require.Thatf(t, c.URL() == public, "URL %q, want the public address", c.URL())
	require.That(t, tcpHits.Load() == 0, "local dial reached TCP or a proxy")
	for _, s := range []string{"", "relative.sock"} {
		_, err = DialLocal(ctx, public, "private", s)
		require.Thatf(t, errors.Is(err, ErrNoLocalSocket), "socket %q: %v", s, err)
	}
	_, err = DialLocal(ctx, public+"?token=x", "private", socket)
	require.That(t, err != nil, "accepted a query in the public address")
	for _, bad := range []string{public + "%0a", "ws://user:pass@127.0.0.1:8765/ws", public + "#frag", "ws://127.0.0.1:99999/ws", "http://127.0.0.1:8765/ws"} {
		_, err = DialLocal(ctx, bad, "private", socket)
		require.Thatf(t, err != nil, "accepted invalid public address %q", bad)
	}
}

func TestDialLocalRequiresRPCVersion(t *testing.T) {
	for _, selected := range []string{"", "mogu.rpc.v1", "MOGU.RPC.V2", "mogu.rpc.v3", "mogu.rpc.v4", "mogu.rpc.v5", "mogu.rpc.v6", "mogu.rpc.v7", "mogu.rpc.v8", "MOGU.RPC.V9", "mogu.rpc.v10", "mogu.rpc.v11", "mogu.rpc.v12", "mogu.rpc.v13", "mogu.rpc.v14", "mogu.rpc.v15"} {
		socket := unixServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if selected != "" {
				w.Header().Set("Sec-WebSocket-Protocol", selected)
			}
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			c.CloseNow()
		}))
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		c, err := DialLocal(ctx, "ws://localhost/ws", "private", socket)
		if c != nil {
			c.Close()
		}
		cancel()
		require.Thatf(t, c == nil && err != nil && !errors.Is(err, context.DeadlineExceeded), "selected %q: %v", selected, err)
	}
}

// An explicit address never receives the locally discovered credential, and
// a record without a socket fails closed instead of using TCP.
func TestDiscoverKeepsPrivateTokenLocal(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	t.Setenv(proto.EnvURL, "")
	t.Setenv(proto.EnvToken, "")
	rec := proto.Endpoint{URL: "ws://127.0.0.1:8765/ws", Token: "private"}
	require.NoError(t, endpoint.Write(dir, rec))
	if _, err := Discover("", ""); !errors.Is(err, ErrNoLocalSocket) {
		t.Fatalf("record without socket: %v", err)
	}
	if _, err := Discover(rec.URL, ""); err == nil {
		t.Fatal("explicit address equal to the record used the private token")
	}
	rec.Socket = "/tmp/x/daemon.sock"
	require.NoError(t, endpoint.Write(dir, rec))
	local, err := Discover("", "")
	require.Thatf(t, err == nil && local.Local && local.Token == "private" && local.Socket == rec.Socket, "%+v %v", local, err)
	r, err := Discover(rec.URL, "mogu_dev_x")
	require.Thatf(t, err == nil && !r.Local && r.Token == "mogu_dev_x" && r.Socket == "", "%+v %v", r, err)
}
