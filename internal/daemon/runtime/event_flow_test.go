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
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestDirectEventQueueAppliesBackpressure(t *testing.T) {
	for _, mib := range []int{6, 20} {
		t.Run(fmt.Sprint(mib), func(t *testing.T) {
			c := eventLoopFixture(t, true)
			payload := json.RawMessage(strings.Repeat("x", mib<<20))
			accepted := make(chan int, 5)
			go func() {
				defer close(accepted)
				for i := 0; i < 5; i++ {
					select {
					case c.incoming <- Event{Data: payload}:
					case <-c.stop:
						return
					}
					select {
					case accepted <- i:
					case <-c.stop:
						return
					}
				}
			}()
			limit := 1
			if mib == 6 {
				limit = 3
			}
			for i := 0; i < limit; i++ {
				select {
				case <-accepted:
				case <-time.After(time.Second):
					t.Fatal("legal burst blocked too early")
				}
			}
			select {
			case <-accepted:
				t.Fatal("queue kept reading past its bounded soft limit")
			case <-time.After(30 * time.Millisecond):
			}
			for i := 0; i < 5; {
				batch, ok := readEventBatch(t, c)
				require.That(t, ok, "queue disconnected a slow consumer")
				i += len(batch)
				for range batch {
					select {
					case <-accepted:
					default:
					}
				}
			}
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
		}
		if json.Unmarshal(scanner.Bytes(), &command) != nil {
			os.Exit(3)
		}
		text := strings.Repeat("x", command.MiB<<20)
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
	for _, mib := range []int{6, 20} {
		t.Run(fmt.Sprint(mib), func(t *testing.T) {
			c := largeNativeClient(t)
			// Generous: the race detector on a small CI runner needs well over
			// ten seconds for the 20 MiB case. The test is about survival, not speed.
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			reply := make(chan error, 1)
			go func() { _, err := c.Call(ctx, map[string]any{"type": "burst", "MiB": mib}); reply <- err }()
			// A stalled view creates the formerly fatal large-result burst. Calls
			// and event consumption remain concurrent, as in the real UI.
			time.Sleep(50 * time.Millisecond)
			for _, kind := range []string{"tool_execution_end", "message_start", "message_end"} {
				e := readTestEvent(t, ctx, c)
				var envelope struct{ Type string }
				require.Thatf(t, json.Unmarshal(e.Data, &envelope) == nil && envelope.Type == kind && len(e.Data) >= mib<<20, "lost/reordered large native %s", kind)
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
	reply := make(chan error, 1)
	go func() { _, err := c.Call(ctx, map[string]any{"type": "burst", "MiB": 20}); reply <- err }()
	// The second 20 MiB frame cannot fit in the pipe: writing it requires
	// the reader to have handed off the first, already over the queue limit.
	tick := time.NewTicker(10 * time.Millisecond)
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
