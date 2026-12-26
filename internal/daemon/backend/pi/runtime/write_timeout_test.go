package runtime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

// Read one byte, then wait for permission to drain the pipe. The handshake
// proves the parent's first large write has started before a test cancels it.
func TestRPCWriteChild(t *testing.T) {
	gate := os.Getenv("MOGU_RPC_WRITE_GATE")
	if gate == "" {
		return
	}
	var first [1]byte
	if _, err := io.ReadFull(os.Stdin, first[:]); err != nil {
		os.Exit(2)
	}
	encoder := json.NewEncoder(os.Stdout)
	_ = encoder.Encode(map[string]any{"type": "write_started"})
	for {
		if _, err := os.Stat(gate); err == nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	scanner := bufio.NewScanner(io.MultiReader(bytes.NewReader(first[:]), os.Stdin))
	scanner.Buffer(make([]byte, 4096), 8<<20)
	for scanner.Scan() {
		var command struct {
			Type, ID string
		}
		if json.Unmarshal(scanner.Bytes(), &command) != nil {
			os.Exit(3)
		}
		log, err := os.OpenFile(os.Getenv("MOGU_RPC_WRITE_LOG"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			os.Exit(4)
		}
		_, _ = log.WriteString(command.Type + "\n")
		_ = log.Close()
		_ = encoder.Encode(map[string]any{"type": "response", "id": command.ID, "success": true})
	}
	os.Exit(0)
}

func writeTestClient(t *testing.T) (*Client, string, string) {
	t.Helper()
	root := t.TempDir()
	gate, log := filepath.Join(root, "drain"), filepath.Join(root, "received")
	t.Setenv("MOGU_RPC_WRITE_GATE", gate)
	t.Setenv("MOGU_RPC_WRITE_LOG", log)
	c := rpcFixtureClient(t, "TestRPCWriteChild", Config{NoSession: true, AgentDir: root})
	return c, gate, log
}

func beginLargeTestWrite(t *testing.T, c *Client, ctx context.Context, kind string) <-chan error {
	t.Helper()
	result := make(chan error, 1)
	go func() {
		_, err := c.Call(ctx, map[string]any{"type": kind, "value": strings.Repeat("x", 512<<10)})
		result <- err
	}()
	select {
	case event := <-c.Events():
		require.Thatf(t, bytes.Contains(event.Data, []byte(`"write_started"`)), "missing write handshake: %+v", event)
	case <-time.After(5 * time.Second):
		t.Fatal("write did not start")
	}
	return result
}

func releaseWrite(t *testing.T, gate string) {
	t.Helper()
	require.NoError(t, os.WriteFile(gate, nil, 0600))
}

// Isolate the pre-enqueue paths: with a live write queue, select could
// accept the command before observing cancellation or shutdown.
func TestSendBeforeEnqueue(t *testing.T) {
	t.Parallel()
	closed := make(chan struct{})
	close(closed)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for _, c := range []*Client{{stop: closed}, {done: closed}} {
		c.exitErr = io.ErrClosedPipe
		err := c.Send(ctx, nil)
		require.That(t, errors.Is(err, io.ErrClosedPipe), err)
	}
	cancel()
	err := new(Client).Send(ctx, nil)
	require.That(t, errors.Is(err, context.Canceled), err)
}

func TestStartedWriteCancellationInvalidatesTransport(t *testing.T) {
	for _, name := range []string{"cancel", "deadline"} {
		t.Run(name, func(t *testing.T) {
			c, gate, log := writeTestClient(t)
			timeout := time.Second
			if name == "deadline" {
				timeout = 100 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			result := beginLargeTestWrite(t, c, ctx, "expired")
			want := context.DeadlineExceeded
			if name == "cancel" {
				want = context.Canceled
				cancel()
			}
			select {
			case err := <-result:
				require.Thatf(t, errors.Is(err, want), "call error = %v, want %v", err, want)
			case <-time.After(3 * time.Second):
				t.Fatal("call ignored cancellation")
			}
			select {
			case <-c.stop:
			default:
				t.Fatal("partially written transport remained usable")
			}
			// Even if the backend resumes immediately after Call returns, it
			// must not receive the rest of the cancelled JSONL command.
			releaseWrite(t, gate)
			next, stop := context.WithTimeout(context.Background(), time.Second)
			defer stop()
			err := c.Send(next, map[string]any{"type": "later"})
			require.Thatf(t, err != nil && next.Err() == nil, "subsequent send did not fail promptly: %v", err)
			_ = c.Close()
			select {
			case <-c.writeDone:
			default:
				t.Fatal("writer survived close")
			}
			_, err = os.Stat(log)
			require.Thatf(t, errors.Is(err, os.ErrNotExist), "cancelled command reached the backend: %v", err)
		})
	}
}

func TestQueuedWriteCancellationKeepsTransportHealthy(t *testing.T) {
	c, gate, log := writeTestClient(t)
	first, cancelFirst := context.WithCancel(context.Background())
	defer cancelFirst()
	result := beginLargeTestWrite(t, c, first, "first")
	queued, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err := c.Send(queued, map[string]any{"type": "cancelled"})
	require.That(t, errors.Is(err, context.DeadlineExceeded), err)
	select {
	case <-c.stop:
		t.Fatal("cancelling a queued request killed the active writer")
	default:
	}
	releaseWrite(t, gate)
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("active write did not resume")
	}
	cancelFirst() // A completed write must not close the connection later.
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_, err = c.Call(ctx, map[string]any{"type": "healthy", "value": "ok"})
	require.NoError(t, err)
	received, err := os.ReadFile(log)
	require.Thatf(t, err == nil && string(received) == "first\nhealthy\n", "unexpected delivered commands: %q (%v)", received, err)
}

func TestWriteCancellationAndConcurrentClose(t *testing.T) {
	c, _, _ := writeTestClient(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := beginLargeTestWrite(t, c, ctx, "cancelled")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Go(func() {
			if err := c.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	cancel()
	closed := make(chan struct{})
	go func() { wg.Wait(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(4 * time.Second):
		t.Fatal("concurrent cancellation/close deadlocked")
	}
	select {
	case <-c.done:
	default:
		t.Fatal("child survived close")
	}
	err := <-result
	require.That(t, err != nil, "cancelled partial write succeeded")
}
