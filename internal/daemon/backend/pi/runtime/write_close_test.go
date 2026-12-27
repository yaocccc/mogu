package runtime

import (
	"bytes"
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
	writes, lines int
	short         bool
}

func (p *gatedStdin) Write(data []byte) (int, error) {
	p.writes++
	p.lines += bytes.Count(data, []byte{'\n'})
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

// Neither a short prefix nor a cancellation while it is blocked may
// promote a prompt or send the closing bytes that make it executable.
func TestIncompletePromptBody(t *testing.T) {
	for _, mode := range []string{"short", "cancel", "closed"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				in := &gatedStdin{release: make(chan struct{}), short: mode == "short"}
				c := &Client{stdin: in, stop: make(chan struct{})}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				result := make(chan error, 1)
				go func() {
					result <- c.writeRecord(&writeRequest{ctx: ctx, data: []byte("{\"type\":\"prompt\"}\n"), prompt: "abandoned"})
				}()
				synctest.Wait()
				switch mode {
				case "cancel":
					cancel()
				case "closed":
					close(c.stop)
				}
				close(in.release)
				err := <-result
				if err == nil || mode == "short" && !errors.Is(err, io.ErrShortWrite) ||
					mode == "cancel" && !errors.Is(err, context.Canceled) {
					t.Fatalf("prefix failure lost: %v", err)
				}
				if c.lastPrompt.Load() != nil || in.writes != 1 || in.lines != 0 {
					t.Fatal("incomplete prompt became eligible or a second write was attempted")
				}
			})
		})
	}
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

func TestStopWritesIdempotentAndUnblocksSendBeforeClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		in := &gatedStdin{release: make(chan struct{}), exit: make(chan struct{})}
		c := &Client{
			stdin: in, stdout: locallyClosedPipe{}, done: in.exit,
			guard: &writerGuard{}, sessionFile: "session.jsonl",
			stop: make(chan struct{}), stopWrites: make(chan struct{}), closeDone: make(chan struct{}),
			writes: make(chan *writeRequest, 1), writeDone: make(chan struct{}),
			pending: make(map[string]pendingCall),
		}
		c.killOnce.Do(func() {})
		go c.writeLoop()

		active := make(chan error, 1)
		go func() { active <- c.Send(t.Context(), map[string]any{"type": "first"}) }()
		synctest.Wait()

		// Fill the 1-slot buffer (queued) and block another sender on enqueue (overflow).
		queued := make(chan error, 1)
		go func() { queued <- c.Send(t.Context(), map[string]any{"type": "queued"}) }()
		synctest.Wait()

		overflow := make(chan error, 1)
		go func() { overflow <- c.Send(t.Context(), map[string]any{"type": "overflow"}) }()
		synctest.Wait()

		// StopWrites WITHOUT calling Close (c.stop remains open!).
		stopDone := make(chan struct{})
		go func() {
			c.StopWrites()
			c.StopWrites() // Must be idempotent (no double-close panic).
			close(stopDone)
		}()
		synctest.Wait()

		// Release the active write; writeLoop exits and closes writeDone.
		close(in.release)
		synctest.Wait()

		// Active write succeeded; both queued and overflow Sends must unblock
		// promptly even though c.stop is still open!
		if err := <-active; err != nil {
			t.Fatalf("active write failed: %v", err)
		}
		select {
		case err := <-queued:
			if err == nil {
				t.Fatal("queued write succeeded after StopWrites")
			}
		default:
			t.Fatal("queued Send stalled after StopWrites before Close")
		}
		select {
		case err := <-overflow:
			if err == nil {
				t.Fatal("overflow write succeeded after StopWrites")
			}
		default:
			t.Fatal("overflow Send stalled after StopWrites before Close")
		}
		<-stopDone
		if err := c.Close(); err != nil {
			t.Fatalf("Close failed: %v", err)
		}
	})
}
