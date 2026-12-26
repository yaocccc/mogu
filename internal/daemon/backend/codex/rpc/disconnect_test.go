//go:build unix

package rpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/stdiorpc"
	"github.com/yaocccc/mogu/internal/require"
)

func newPipeCodexClient(inW, outR *os.File) *Client {
	return &Client{
		conn:     stdiorpc.NewPipe(inW, outR, codexConnOpts()),
		events:   make(chan Event),
		incoming: make(chan Event),
		pending:  make(map[int64]*pendingCall),
		requests: make(map[string]*Request),
		seen:     make(map[string]struct{}),
	}
}

func TestDisconnectPreservesCorrelatedReceipt(t *testing.T) {
	t.Run("explicit_accept_and_reject", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			replyJSON string
			wantCode  int64 // 0 means accepted
		}{
			{
				name:      "accept",
				replyJSON: `{"id":1,"result":{"turn":{"id":"turn-1"}}}`,
			},
			{
				name:      "reject_32602",
				replyJSON: `{"id":1,"error":{"code":-32602,"message":"invalid params"}}`,
				wantCode:  -32602,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				inR, inW, err := os.Pipe()
				require.NoError(t, err)
				outR, outW, err := os.Pipe()
				require.NoError(t, err)
				t.Cleanup(func() {
					_ = inR.Close()
					_ = inW.Close()
					_ = outR.Close()
					_ = outW.Close()
				})

				c := newPipeCodexClient(inW, outR)
				defer c.Close()

				// Record two prior notifications so CallTurnWritten must preserve received == 2.
				c.mu.Lock()
				c.received = 2
				c.mu.Unlock()

				matched := make(chan struct{})
				releaseReply := make(chan struct{})
				callerWoke := make(chan struct{})
				c.testBeforeReply = func() {
					close(matched)
					<-releaseReply
				}
				c.testAfterWaitErr = func() {
					close(callerWoke)
				}

				written := make(chan struct{})
				type callOut struct {
					written bool
					before  uint64
					result  json.RawMessage
					err     error
				}
				callDone := make(chan callOut, 1)
				go func() {
					ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
					defer cancel()
					var raw json.RawMessage
					w, before, err := c.CallTurnWritten(ctx, "turn/start", map[string]any{"threadId": "th-1"}, &raw, written)
					callDone <- callOut{written: w, before: before, result: raw, err: err}
				}()

				// Drain the outbound turn/start request so the write completes.
				sc := bufio.NewScanner(inR)
				require.That(t, sc.Scan(), "expected outbound turn/start frame")
				<-written

				frameDone := make(chan error, 1)
				go func() {
					frameDone <- c.frame([]byte(tc.replyJSON))
				}()
				<-matched

				// Trigger a concurrent write failure while frame() still holds c.mu
				// before sending res into call.reply.
				require.NoError(t, inR.Close())
				_, writeErr := c.writeChecked(t.Context(), map[string]any{"method": "ping"}, nil)
				require.That(t, writeErr != nil, "expected concurrent write failure")
				<-c.Done()
				<-callerWoke

				// Yield once before releasing frame() so an unsynchronized caller
				// immediately observes the empty reply channel, whereas a synchronized
				// caller remains blocked on c.mu until frame() publishes res.
				runtime.Gosched()
				close(releaseReply)
				require.NoError(t, <-frameDone)

				got := <-callDone
				require.That(t, got.written, "request frame was written")
				if tc.wantCode == 0 {
					require.NoError(t, got.err)
					require.Thatf(t, string(got.result) == `{"turn":{"id":"turn-1"}}`, "result=%s", got.result)
				} else {
					var remote *RemoteError
					require.Thatf(t, errors.As(got.err, &remote) && remote.Code == tc.wantCode && !errors.Is(got.err, ErrUnknown),
						"expected RemoteError(%d) without ErrUnknown, got %v", tc.wantCode, got.err)
				}
				require.Thatf(t, got.before == 2, "received fence = %d, want 2", got.before)
			})
		}
	})

	t.Run("truly_unknown_without_reply", func(t *testing.T) {
		inR, inW, err := os.Pipe()
		require.NoError(t, err)
		outR, outW, err := os.Pipe()
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = inR.Close()
			_ = inW.Close()
			_ = outR.Close()
			_ = outW.Close()
		})

		c := newPipeCodexClient(inW, outR)
		defer c.Close()

		callerWoke := make(chan struct{})
		c.testAfterWaitErr = func() { close(callerWoke) }

		written := make(chan struct{})
		type callOut struct {
			written bool
			before  uint64
			err     error
		}
		callDone := make(chan callOut, 1)
		go func() {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			w, before, err := c.CallTurnWritten(ctx, "turn/start", map[string]any{"threadId": "th-1"}, nil, written)
			callDone <- callOut{written: w, before: before, err: err}
		}()

		sc := bufio.NewScanner(inR)
		require.That(t, sc.Scan(), "expected outbound turn/start frame")
		<-written

		// Disconnect with no correlated reply: must remain ErrUnknown.
		require.NoError(t, inR.Close())
		_, writeErr := c.writeChecked(t.Context(), map[string]any{"method": "ping"}, nil)
		require.That(t, writeErr != nil, "expected concurrent write failure")
		<-c.Done()
		<-callerWoke

		got := <-callDone
		require.Thatf(t, got.written && errors.Is(got.err, ErrUnknown) && errors.Is(got.err, ErrClosed),
			"expected written+ErrUnknown+ErrClosed, got %+v", got)
		// A late unmatched reply after giving up must be safely ignored.
		require.NoError(t, c.frame([]byte(`{"id":1,"result":{"turn":{"id":"late"}}}`)))
	})
}

func TestExitTailProtocolErrorVsNormalEOF(t *testing.T) {
	runCase := func(t *testing.T, corruptTail bool) {
		t.Helper()
		p := sandbox(t)
		bin := filepath.Join(p.cfg.Home, "tail-codex")
		trigger := filepath.Join(p.cfg.Home, "trigger.fifo")
		require.NoError(t, syscall.Mkfifo(trigger, 0o600))

		tailLine := `{"method":"fixture/event","params":{"index":1}}`
		if corruptTail {
			tailLine = `{corrupt-tail`
		}
		script := `#!/usr/bin/env python3
import json, os, sys
home = os.environ["CODEX_HOME"]
for line in sys.stdin:
    msg = json.loads(line)
    m = msg.get("method")
    if m == "initialize":
        sys.stdout.write(json.dumps({"id": msg["id"], "result": {"userAgent": "fake", "codexHome": home}}) + "\n")
        sys.stdout.flush()
    elif m == "fixture/tail":
        with open(os.path.join(home, "trigger.fifo"), "r"):
            pass
        sys.stdout.write('{"method":"fixture/event","params":{"index":0}}\n')
        if ` + boolPy(corruptTail) + `:
            sys.stdout.write(` + jsonString(tailLine+"\n") + `)
        else:
            sys.stdout.write(json.dumps({"id": msg["id"], "result": {"value": "tail-ok"}}) + "\n")
            sys.stdout.write(` + jsonString(tailLine+"\n") + `)
        sys.stdout.flush()
        os._exit(0)
`
		require.NoError(t, os.WriteFile(bin, []byte(script), 0o700))
		p.cfg.Bin = bin

		c, err := Start(t.Context(), p.cfg)
		require.NoError(t, err)
		defer c.Close()

		type tailRes struct {
			written bool
			val     string
			err     error
		}
		written := make(chan struct{})
		callDone := make(chan tailRes, 1)
		go func() {
			var out struct{ Value string }
			w, err := c.CallWritten(t.Context(), "fixture/tail", nil, &out, written)
			callDone <- tailRes{written: w, val: out.Value, err: err}
		}()
		<-written

		// Hold c.mu so c.read() pauses on the first tail notification before
		// reading the second tail frame, guaranteeing reap() records ErrClosed
		// first when the leader exits.
		c.mu.Lock()
		f, err := os.OpenFile(trigger, os.O_WRONLY, 0)
		require.NoError(t, err)
		require.NoError(t, f.Close())

		deadline := time.Now().Add(5 * time.Second)
		for c.Err() == nil {
			if time.Now().After(deadline) {
				c.mu.Unlock()
				t.Fatal("timed out waiting for reap() to record ErrClosed after leader exit")
			}
			runtime.Gosched()
		}
		c.mu.Unlock()

		callRes := <-callDone
		select {
		case <-c.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for connection Done")
		}
		select {
		case <-c.conn.Reaped():
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for subprocess reap")
		}

		var got []Event
		drainDeadline := time.After(5 * time.Second)
	drain:
		for {
			select {
			case ev, ok := <-c.Events():
				if !ok {
					break drain
				}
				got = append(got, ev)
			case <-drainDeadline:
				t.Fatal("timed out draining Events")
			}
		}

		if corruptTail {
			require.Thatf(t, callRes.written && errors.Is(callRes.err, ErrUnknown) && errors.Is(callRes.err, ErrProtocol),
				"expected ErrUnknown+ErrProtocol for call interrupted by corrupt tail, got %+v", callRes)
			require.Thatf(t, errors.Is(c.Err(), ErrProtocol), "expected ErrProtocol after corrupt tail, got %v", c.Err())
			require.Thatf(t, len(got) == 0, "expected queued events dropped on ErrProtocol, got %d", len(got))
		} else {
			require.Thatf(t, callRes.written && callRes.err == nil && callRes.val == "tail-ok",
				"expected valid tail reply, got %+v", callRes)
			require.Thatf(t, errors.Is(c.Err(), ErrClosed), "expected ErrClosed after clean tail EOF, got %v", c.Err())
			require.Thatf(t, len(got) == 2, "expected 2 drained tail events on normal EOF, got %d", len(got))
		}
	}

	t.Run("corrupt_tail_after_exit", func(t *testing.T) { runCase(t, true) })
	t.Run("valid_tail_and_normal_eof", func(t *testing.T) { runCase(t, false) })
}

func boolPy(v bool) string {
	if v {
		return "True"
	}
	return "False"
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
