package daemon

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/require"
)

type stubMessageConn struct {
	writeFn func(context.Context, websocket.MessageType, []byte) error
}

func (s *stubMessageConn) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	<-ctx.Done()
	return 0, nil, ctx.Err()
}

func (s *stubMessageConn) Write(ctx context.Context, kind websocket.MessageType, data []byte) error {
	if s.writeFn != nil {
		return s.writeFn(ctx, kind, data)
	}
	return nil
}

type stubPingConn struct {
	pingFn func(context.Context) error
}

func (s *stubPingConn) Ping(ctx context.Context) error {
	if s.pingFn != nil {
		return s.pingFn(ctx)
	}
	return nil
}

func (s *stubPingConn) CloseNow() error { return nil }

func TestPeerSendByteBudget(t *testing.T) {
	t.Parallel()
	t.Run("stalled peer dropped on byte limit before channel full", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		p := &peer{
			ctx:      ctx,
			cancel:   cancel,
			out:      make(chan outgoing, 16),
			outLimit: 1024,
		}
		p.send(outgoing{data: bytes.Repeat([]byte("a"), 600)})
		require.That(t, ctx.Err() == nil && p.outBytes.Load() == 600)

		// Second 600-byte message exceeds 1024-byte budget even though len(out) == 1 < 16.
		p.send(outgoing{data: bytes.Repeat([]byte("b"), 600)})
		require.That(t, ctx.Err() != nil && p.outBytes.Load() == 600 && len(p.out) == 1)
	})

	t.Run("active writer releases byte budget continuously", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		written := make(chan int, 32)
		p := &peer{
			ctx:      ctx,
			cancel:   cancel,
			out:      make(chan outgoing, 16),
			outLimit: 1024,
			wire: &stubMessageConn{writeFn: func(_ context.Context, _ websocket.MessageType, data []byte) error {
				written <- len(data)
				return nil
			}},
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			p.writeLoop()
		}()
		payload := bytes.Repeat([]byte("x"), 512)
		for range 8 {
			p.send(outgoing{data: payload})
			require.That(t, ctx.Err() == nil)
			select {
			case n := <-written:
				require.That(t, n == len(payload))
			case <-time.After(time.Second):
				t.Fatal("timed out waiting for write")
			}
		}
		require.That(t, p.outBytes.Load() == 0)
		cancel()
		<-done
	})
}

func TestPeerWriteLoopNotBlockedByPing(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	pingStarted := make(chan struct{})
	releasePing := make(chan struct{})
	writes := make(chan []byte, 4)

	p := &peer{
		ctx:          ctx,
		cancel:       cancel,
		out:          make(chan outgoing, 8),
		outLimit:     1 << 20,
		pingInterval: 5 * time.Millisecond,
		pingTimeout:  time.Second,
		c: &stubPingConn{pingFn: func(pctx context.Context) error {
			select {
			case <-pingStarted:
			default:
				close(pingStarted)
			}
			select {
			case <-releasePing:
				return nil
			case <-pctx.Done():
				return pctx.Err()
			}
		}},
		wire: &stubMessageConn{writeFn: func(_ context.Context, _ websocket.MessageType, data []byte) error {
			writes <- append([]byte(nil), data...)
			return nil
		}},
	}

	var wg sync.WaitGroup
	wg.Go(p.writeLoop)
	wg.Go(p.pingLoop)

	select {
	case <-pingStarted:
	case <-time.After(time.Second):
		t.Fatal("pingLoop did not start ping")
	}

	// While Ping is stalled in flight, writeLoop must still drain messages immediately.
	p.send(outgoing{data: []byte(`{"event":"tick"}`)})
	select {
	case got := <-writes:
		require.That(t, string(got) == `{"event":"tick"}`)
	case <-time.After(time.Second):
		t.Fatal("writeLoop blocked while Ping was in flight")
	}

	close(releasePing)
	cancel()
	wg.Wait()
}

func TestPeerPingFailureCancelsPeer(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	p := &peer{
		ctx:          ctx,
		cancel:       cancel,
		out:          make(chan outgoing, 4),
		pingInterval: 5 * time.Millisecond,
		pingTimeout:  50 * time.Millisecond,
		c: &stubPingConn{pingFn: func(context.Context) error {
			return errors.New("pong timeout")
		}},
		wire: &stubMessageConn{},
	}

	var wg sync.WaitGroup
	wg.Go(p.writeLoop)
	wg.Go(p.pingLoop)

	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("failed ping did not cancel peer")
	}
	wg.Wait()
}
