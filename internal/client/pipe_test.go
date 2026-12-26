package client

import (
	"errors"
	"testing"
	"testing/synctest"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPipeCallsOrderedEventsAndSynctest(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		c, peer := NewPipe("ws://127.0.0.1:1/ws")
		defer c.Close()
		defer peer.Close()
		require.That(t, c.URL() == "ws://127.0.0.1:1/ws", c.URL())

		done := make(chan struct{})
		go func() {
			defer close(done)
			f, err := peer.ReadFrame(ctx)
			if err != nil {
				return
			}
			_ = peer.WriteFrame(ctx, proto.Frame{ID: f.ID, Result: f.Params})
			f, err = peer.ReadFrame(ctx)
			if err != nil {
				return
			}
			_ = peer.WriteFrame(ctx, proto.Frame{Event: "before"})
			_ = peer.WriteFrame(ctx, proto.Frame{ID: f.ID, Result: []byte(`"ok"`)})
			_ = peer.WriteFrame(ctx, proto.Frame{Event: "after"})
			_, _ = peer.ReadFrame(ctx)
			_ = peer.Close()
		}()

		var got int
		require.NoError(t, c.Call(ctx, "echo", 42, &got))
		require.That(t, got == 42, got)

		require.NoError(t, c.Ordered(ctx, "ordered", nil, "tag"))
		a, b, d := <-c.Events(), <-c.Events(), <-c.Events()
		require.That(t, a.Event == "before" && b.Tag == "tag" && d.Event == "after", a, b, d)

		err := c.Call(ctx, "close", nil, nil)
		require.That(t, err != nil, "expected disconnect error")
		<-c.Done()
		<-peer.Done()
		<-done
	})
}

func TestPipeInvalidJSONReportsProtocolError(t *testing.T) {
	t.Parallel()
	c, peer := NewPipe("ws://127.0.0.1:1/ws")
	defer c.Close()
	defer peer.Close()
	require.NoError(t, peer.WriteRaw(t.Context(), []byte("{not-json")))
	<-c.Done()
	require.That(t, errors.Is(c.Err(), ErrDaemonProtocol), c.Err())
}
