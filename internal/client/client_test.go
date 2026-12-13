package client

import (
	"context"
	"errors"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func server(t *testing.T, h func(context.Context, *websocket.Conn)) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mogu_dev_clientTestCredential0001" {
			http.Error(w, "unauthorized", 401)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		h(r.Context(), ws)
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + proto.WSPath
}
func TestCorrelatedCallsOrderedResponseAndEvents(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	address := server(t, func(ctx context.Context, c *websocket.Conn) {
		var a, b proto.Frame
		if wsjson.Read(ctx, c, &a) != nil || wsjson.Read(ctx, c, &b) != nil {
			return
		}
		for _, f := range []proto.Frame{b, a} {
			wsjson.Write(ctx, c, proto.Frame{ID: f.ID, Result: f.Params})
		}
		var q proto.Frame
		wsjson.Read(ctx, c, &q)
		wsjson.Write(ctx, c, proto.Frame{Event: "one"})
		wsjson.Write(ctx, c, proto.Frame{ID: q.ID, Error: &proto.Error{Code: proto.CodeBusy, Message: "busy"}})
		wsjson.Write(ctx, c, proto.Frame{Event: "two"})
		wsjson.Read(ctx, c, &q)
		wsjson.Write(ctx, c, proto.Frame{ID: q.ID, Error: &proto.Error{Code: proto.CodeReadOnly, Message: "owned"}})
		wsjson.Read(ctx, c, &q)
	})
	c, e := Dial(ctx, address, "mogu_dev_clientTestCredential0001")
	require.NoError(t, e)
	defer c.Close()
	values := []int{42, 17}
	done := make(chan bool, len(values))
	for _, n := range values {
		go func() { var got int; e := c.Call(ctx, "echo", n, &got); done <- e == nil && got == n }()
	}
	for range values {
		require.That(t, <-done, "responses crossed")
	}
	require.NoError(t, c.Ordered(ctx, "close", nil, "tag"))
	if a, b, d := <-c.Events(), <-c.Events(), <-c.Events(); a.Event != "one" || b.Tag != "tag" || b.Error.Code != proto.CodeBusy || d.Event != "two" {
		t.Fatal(a, b, d)
	}
	var pe *proto.Error
	if e := c.Call(ctx, "write", nil, nil); !errors.As(e, &pe) || pe.Code != proto.CodeReadOnly {
		t.Fatal(e)
	}
	if e := c.Call(ctx, "disconnect", nil, nil); e == nil {
		t.Fatal("missing EOF")
	}
	<-c.Done()
	require.That(t, c.Err() != nil && c.Call(ctx, "again", nil, nil) != nil, "call after close")
}
func TestAuthAndCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	received := make(chan struct{})
	address := server(t, func(ctx context.Context, c *websocket.Conn) {
		var f proto.Frame
		if wsjson.Read(ctx, c, &f) != nil {
			return
		}
		close(received)
		late := f
		if wsjson.Read(ctx, c, &f) != nil {
			return
		}
		wsjson.Write(ctx, c, proto.Frame{ID: late.ID})
		wsjson.Write(ctx, c, proto.Frame{ID: f.ID, Result: []byte(`true`)})
		wsjson.Read(ctx, c, &f)
	})
	if _, e := Dial(ctx, address, "mogu_dev_wrongTestCredential0001"); e == nil || !strings.Contains(e.Error(), "401") {
		t.Fatal(e)
	}
	c, e := Dial(ctx, address, "mogu_dev_clientTestCredential0001")
	require.NoError(t, e)
	defer c.Close()
	wait, stop := context.WithCancel(ctx)
	res := make(chan error, 1)
	go func() { res <- c.Call(wait, "wait", nil, nil) }()
	select {
	case <-received:
		stop()
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.That(t, errors.Is(<-res, context.Canceled), "didn't cancel")
	var ok bool
	if e := c.Call(ctx, "next", nil, &ok); e != nil || !ok {
		t.Fatal(e)
	}
}
func TestDiscoveryDoesNotLeakToken(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(proto.EnvStateDir, dir)
	t.Setenv(proto.EnvURL, "")
	t.Setenv(proto.EnvToken, "")
	if _, e := Discover("", ""); !errors.Is(e, endpoint.ErrNotRunning) {
		t.Fatal(e)
	}
	require.NoError(t, endpoint.Write(dir, proto.Endpoint{URL: "ws://localhost/ws", Token: "private", Socket: "/run/mogu/daemon.sock"}))
	local, e := Discover("", "")
	require.That(t, e == nil && local.Local && local.Token == "private" && local.Socket != "", e)
	t.Setenv(proto.EnvURL, "wss://remote/ws")
	if _, e := Discover("", ""); e == nil {
		t.Fatal("local credential leaked to a remote")
	}
	t.Setenv(proto.EnvToken, "remote")
	r, e := Discover("", "")
	require.That(t, e == nil && !r.Local && r.Token == "remote", e)
}
