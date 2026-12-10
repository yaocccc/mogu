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
)

// unixServer serves h on a fresh Unix socket and returns its path.
func unixServer(t *testing.T, h http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "mogu-sock")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "daemon.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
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
		c, err := websocket.Accept(w, r, nil)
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
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var ok bool
	if err = c.Call(ctx, "x", nil, &ok); err != nil || !ok {
		t.Fatal(err)
	}
	if auth.Load() != "Bearer private" || path.Load() != proto.WSPath {
		t.Fatalf("auth %v path %v", auth.Load(), path.Load())
	}
	if c.URL() != public {
		t.Fatalf("URL %q, want the public address", c.URL())
	}
	if tcpHits.Load() != 0 {
		t.Fatal("local dial reached TCP or a proxy")
	}
	for _, s := range []string{"", "relative.sock"} {
		if _, err = DialLocal(ctx, public, "private", s); !errors.Is(err, ErrNoLocalSocket) {
			t.Fatalf("socket %q: %v", s, err)
		}
	}
	if _, err = DialLocal(ctx, public+"?token=x", "private", socket); err == nil {
		t.Fatal("accepted a query in the public address")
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
	if err := endpoint.Write(dir, rec); err != nil {
		t.Fatal(err)
	}
	if _, err := Discover("", ""); !errors.Is(err, ErrNoLocalSocket) {
		t.Fatalf("record without socket: %v", err)
	}
	if _, err := Discover(rec.URL, ""); err == nil {
		t.Fatal("explicit address equal to the record used the private token")
	}
	rec.Socket = "/tmp/x/daemon.sock"
	if err := endpoint.Write(dir, rec); err != nil {
		t.Fatal(err)
	}
	local, err := Discover("", "")
	if err != nil || !local.Local || local.Token != "private" || local.Socket != rec.Socket {
		t.Fatalf("%+v %v", local, err)
	}
	r, err := Discover(rec.URL, "mogu_dev_x")
	if err != nil || r.Local || r.Token != "mogu_dev_x" || r.Socket != "" {
		t.Fatalf("%+v %v", r, err)
	}
}
