package runtime

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"
)

// Hold the write result just before it reaches writeLoop.
type gatedStdin struct {
	release, exit chan struct{}
	writes        int
	short         bool
}

func (p *gatedStdin) Write(data []byte) (int, error) {
	p.writes++
	<-p.release
	if p.short {
		return len(data) - 1, nil
	}
	return len(data), nil
}

func (p *gatedStdin) Close() error {
	close(p.exit)
	return nil
}

func TestBindingWriteClose(t *testing.T) {
	for _, mode := range []string{"complete", "stuck", "short"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				in := &gatedStdin{release: make(chan struct{}), exit: make(chan struct{}), short: mode == "short"}
				c := &Client{
					stdin: in, stdout: locallyClosedPipe{}, done: in.exit,
					guard: &writerGuard{}, sessionFile: "session.jsonl",
					stop: make(chan struct{}), stopWrites: make(chan struct{}), closeDone: make(chan struct{}),
					writes: make(chan *writeRequest, 2), writeDone: make(chan struct{}),
					pending: make(map[string]pendingCall),
				}
				c.killOnce.Do(func() {}) // No process behind the in-memory pipes.
				go c.writeLoop()
				ctx, cancel := context.WithCancel(t.Context())
				call := make(chan error, 1)
				go func() {
					defer cancel()
					_, err := c.Call(ctx, map[string]any{"type": "get_state"})
					call <- err
				}()
				synctest.Wait()
				queued := make(chan error, 1)
				go func() { queued <- c.Send(t.Context(), map[string]any{"type": "prompt"}) }()
				synctest.Wait()
				if in.writes != 1 || len(c.writes) != 1 {
					t.Fatal("expected one started and one queued write")
				}

				start := time.Now()
				closed := make(chan error, 1)
				go func() {
					c.StopWrites()
					cancel() // Binding pump exits.
					closed <- c.Close()
				}()
				synctest.Wait()
				if c.Send(t.Context(), map[string]any{"type": "late"}) == nil || len(c.writes) != 1 {
					t.Error("accepted a new write during shutdown")
				}
				if mode == "stuck" {
					<-c.stop // Only the shutdown deadline can release this write.
				}
				close(in.release)
				err := <-closed
				switch mode {
				case "complete":
					if err != nil || !time.Now().Equal(start) {
						t.Fatalf("close should finish without an RPC reply: elapsed=%v err=%v", time.Since(start), err)
					}
				case "stuck":
					if err == nil || !c.forcedShutdown.Load() || !errors.Is(c.Err(), context.DeadlineExceeded) || time.Since(start) != writerExitGrace {
						t.Fatalf("stalled write: close after %v: %v (%v)", time.Since(start), err, c.Err())
					}
				case "short":
					if err == nil || !errors.Is(c.Err(), io.ErrShortWrite) {
						t.Fatalf("lost short write: %v (%v)", err, c.Err())
					}
				}
				if <-call == nil || <-queued == nil || in.writes != 1 {
					t.Fatal("unanswered call or queued write succeeded, or queued command reached stdin")
				}
			})
		})
	}
}
