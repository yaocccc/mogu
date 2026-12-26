package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestDirectEventQueueAppliesBackpressure(t *testing.T) {
	t.Parallel()
	require.That(t, eventQueueBytes == 16*1024*1024, "production eventQueueBytes changed")
	for _, tc := range []struct {
		mib   int
		limit uint64
	}{{6, 3}, {20, 1}} {
		t.Run(fmt.Sprint(tc.mib), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				c := &Client{incoming: make(chan Event), events: make(chan Event), stop: make(chan struct{})}
				go c.eventLoop()
				const total = 5
				size := tc.mib << 20
				// Overlapping read-only windows keep one payload allocation per case.
				data := make(json.RawMessage, size+total)
				for i := range total {
					data[i] = byte(i)
				}
				go func() {
					defer close(c.incoming)
					for i := range total {
						c.emit(Event{Data: data[i : i+size]})
					}
				}()

				synctest.Wait()
				require.Thatf(t, c.EnqueuedEvents() == tc.limit, "admitted %d events before draining, want %d", c.EnqueuedEvents(), tc.limit)

				received := 0
				for event := range c.Events() {
					require.Thatf(t, len(event.Data) == size && int(event.Data[0]) == received, "missing or out-of-order event %d", received)
					received++
				}
				require.Thatf(t, received == total, "received %d events, want %d", received, total)
			})
		})
	}
}

// Mirrors the native SDK's three copies of a completed tool result. Each is
// a distinct legal JSONL frame; there is no shared broker or snapshot wrapper.
func TestLargeNativeBurstProcess(t *testing.T) {
	if os.Getenv("MOGU_LARGE_NATIVE_BURST") == "" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var command struct {
			ID  string
			MiB int
			KiB int
		}
		if json.Unmarshal(scanner.Bytes(), &command) != nil {
			os.Exit(3)
		}
		text := strings.Repeat("x", command.MiB<<20+command.KiB<<10)
		for i, prefix := range []string{
			`{"type":"tool_execution_end","toolCallId":"large","result":{"content":[{"type":"text","text":"`,
			`{"type":"message_start","message":{"role":"toolResult","toolCallId":"large","content":[{"type":"text","text":"`,
			`{"type":"message_end","message":{"role":"toolResult","toolCallId":"large","content":[{"type":"text","text":"`,
		} {
			_, _ = io.WriteString(os.Stdout, prefix)
			_, _ = io.WriteString(os.Stdout, text)
			_, _ = io.WriteString(os.Stdout, "\"}]}}\n")
			if i == 1 {
				fmt.Fprintln(os.Stderr, "second frame written")
			}
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "response", "id": command.ID, "success": true, "data": map[string]bool{"done": true}})
	}
	os.Exit(0)
}
func largeNativeClient(t *testing.T) *Client {
	t.Helper()
	t.Setenv("MOGU_LARGE_NATIVE_BURST", "1")
	return rpcFixtureClient(t, "TestLargeNativeBurstProcess", Config{NoSession: true})
}
func TestDirectLargeNativeBurstSurvivesSlowConsumer(t *testing.T) {
	require.That(t, eventQueueBytes == 16*1024*1024, "production eventQueueBytes changed")
	type burstCase struct {
		name      string
		mib, kib  int
		queueCap  int
		stallWait time.Duration
	}
	cases := []burstCase{
		{name: "512KiB", kib: 512, queueCap: 1 << 20, stallWait: 10 * time.Millisecond},
	}
	if os.Getenv("MOGU_STRESS") == "1" {
		cases = []burstCase{
			{name: "6MiB", mib: 6, stallWait: 50 * time.Millisecond},
			{name: "20MiB", mib: 20, stallWait: 50 * time.Millisecond},
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := largeNativeClient(t)
			if tc.queueCap > 0 {
				c.eventQueueBytes.Store(int64(tc.queueCap))
			}
			wantBytes := tc.mib<<20 + tc.kib<<10
			// Generous: the race detector on a small CI runner needs well over
			// ten seconds for the 20 MiB case. The test is about survival, not speed.
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			reply := make(chan error, 1)
			go func() {
				_, err := c.Call(ctx, map[string]any{"type": "burst", "MiB": tc.mib, "KiB": tc.kib})
				reply <- err
			}()
			// A stalled view creates the formerly fatal large-result burst. Calls
			// and event consumption remain concurrent, as in the real UI.
			time.Sleep(tc.stallWait)
			for _, kind := range []string{"tool_execution_end", "message_start", "message_end"} {
				e := readTestEvent(t, ctx, c)
				var envelope struct{ Type string }
				require.Thatf(t, json.Unmarshal(e.Data, &envelope) == nil && envelope.Type == kind && len(e.Data) >= wantBytes, "lost/reordered large native %s", kind)
			}
			require.NoError(t, <-reply)
			transportErr := c.Err()
			require.Thatf(t, transportErr == nil, "slow consumer ended transport: %v", transportErr)
		})
	}
}
func TestDirectBackpressureDoesNotBlockClose(t *testing.T) {
	c := largeNativeClient(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := map[string]any{"type": "burst", "KiB": 512}
	if os.Getenv("MOGU_STRESS") == "1" {
		req = map[string]any{"type": "burst", "MiB": 20}
	} else {
		c.eventQueueBytes.Store(512 << 10)
	}
	reply := make(chan error, 1)
	go func() { _, err := c.Call(ctx, req); reply <- err }()
	// The second large frame cannot fit in the pipe: writing it requires
	// the reader to have handed off the first, already over the queue limit.
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(30 * time.Second)
	for written := false; !written; {
		select {
		case err := <-reply:
			t.Fatalf("burst ended before Close: %v", err)
		case <-deadline:
			t.Fatal("burst never reached backpressure")
		case <-tick.C:
			c.mu.Lock()
			written = strings.Contains(string(c.stderrTail), "second frame written")
			c.mu.Unlock()
		}
	}
	start := time.Now()
	require.NoError(t, c.Close())
	require.That(t, time.Since(start) <= 4*time.Second, "stalled event consumer prevented shutdown")
	select {
	case err := <-reply:
		require.That(t, err != nil, "unfinished burst reported success")
	case <-time.After(5 * time.Second):
		t.Fatal("Call did not end after Close")
	}
}
