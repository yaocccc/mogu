package client

import (
	"context"
	"errors"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/secure"
	"github.com/yaocccc/mogu/internal/secure/securetest"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func server(t *testing.T, h func(context.Context, *secure.Conn)) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := securetest.Accept(w, r, "mogu_dev_clientTestCredential0001")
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
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	address := server(t, func(ctx context.Context, c *secure.Conn) {
		var a, b proto.Frame
		if securetest.Read(ctx, c, &a) != nil || securetest.Read(ctx, c, &b) != nil {
			return
		}
		for _, f := range []proto.Frame{b, a} {
			securetest.Write(ctx, c, proto.Frame{ID: f.ID, Result: f.Params})
		}
		var q proto.Frame
		securetest.Read(ctx, c, &q)
		securetest.Write(ctx, c, proto.Frame{Event: "one"})
		securetest.Write(ctx, c, proto.Frame{ID: q.ID, Error: &proto.Error{Code: proto.CodeBusy, Message: "busy"}})
		securetest.Write(ctx, c, proto.Frame{Event: "two"})
		securetest.Read(ctx, c, &q)
		securetest.Write(ctx, c, proto.Frame{ID: q.ID, Error: &proto.Error{Code: proto.CodeReadOnly, Message: "owned"}})
		securetest.Read(ctx, c, &q)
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
func TestOrderedReplyOwnsCancellationAfterPublication(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c := &Client{ctx: t.Context(), writes: make(chan outbound), events: make(chan Message, 1), pending: make(map[uint64]pending)}
		type result struct {
			failed bool
			err    error
		}
		done := make(chan result, 1)
		go func() {
			ok, err := c.OrderedFailed(ctx, "request", nil, "original")
			done <- result{ok, err}
		}()
		id := (<-c.writes).frame.ID
		synctest.Wait()
		// Force the deadline between visible event delivery and the
		// matching waiter notification, without depending on scheduling.
		c.mu.Lock()
		p := c.pending[id]
		delete(c.pending, id)
		f := proto.Frame{ID: id, Error: &proto.Error{Code: proto.CodeBusy}}
		c.events <- Message{Frame: f, Tag: p.tag}
		cancel()
		p.reply <- f
		c.mu.Unlock()
		r := <-done
		require.That(t, r.err == nil && r.failed && (<-c.Events()).Tag == "original", "one reply produced a local failure too", r.err)
	})
}

func TestOrderedCancellationDiscardsLateResponse(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := &Client{ctx: t.Context(), writes: make(chan outbound), events: make(chan Message, 1), pending: make(map[uint64]pending)}
	done := make(chan error, 1)
	go func() { done <- c.Ordered(ctx, "wait", nil, "cancelled") }()
	id := (<-c.writes).frame.ID
	cancel()
	require.That(t, errors.Is(<-done, context.Canceled), "request did not cancel")
	require.That(t, c.deliver(proto.Frame{ID: id}) && len(c.events) == 0, "late reply published")
	require.That(t, c.deliver(proto.Frame{Event: "queued"}), "push was dropped")
	p := pending{tag: "full", reply: make(chan proto.Frame, 1)}
	c.pending[id+1] = p
	require.That(t, !c.deliver(proto.Frame{ID: id + 1}) && len(p.reply) == 0, "queue overflow acknowledged")
}

func TestAuthAndCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	received := make(chan struct{})
	address := server(t, func(ctx context.Context, c *secure.Conn) {
		var f proto.Frame
		if securetest.Read(ctx, c, &f) != nil {
			return
		}
		close(received)
		late := f
		if securetest.Read(ctx, c, &f) != nil {
			return
		}
		securetest.Write(ctx, c, proto.Frame{ID: late.ID})
		securetest.Write(ctx, c, proto.Frame{ID: f.ID, Result: []byte(`true`)})
		securetest.Read(ctx, c, &f)
	})
	if _, e := Dial(ctx, address, "mogu_dev_wrongTestCredential0001"); !errors.Is(e, ErrUnauthorized) {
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
