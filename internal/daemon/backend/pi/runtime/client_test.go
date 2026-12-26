package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestRPCChild(t *testing.T) {
	if os.Getenv("MOGU_RPC_TEST_CHILD") == "" {
		return
	}
	// The Linux descendant fixtures need a live process even with no stdin.
	if os.Getenv("MOGU_RPC_TEST_CHILD") == "blocked" {
		for {
			time.Sleep(time.Hour)
		}
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 16<<20)
	var mu sync.Mutex
	var wg sync.WaitGroup
	emit := func(v any) { mu.Lock(); defer mu.Unlock(); _ = json.NewEncoder(os.Stdout).Encode(v) }
	for scanner.Scan() {
		var c map[string]any
		if json.Unmarshal(scanner.Bytes(), &c) != nil {
			os.Exit(3)
		}
		wg.Go(func() {
			switch c["type"] {
			case "exit_without_reply":
				for i := 0; i < int(c["value"].(float64)); i++ {
					emit(map[string]any{"type": "message_end", "index": i})
				}
				os.Exit(0)
			case "flood":
				for i := 0; i < 700; i++ {
					emit(map[string]any{"type": "future_event", "index": i, "text": "你好"})
				}
			case "native_messages":
				for _, kind := range []string{"message_start", "message_update", "message_end"} {
					emit(map[string]any{"type": kind, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "native message"}}}})
				}
			case "failure":
				emit(map[string]any{"id": c["id"], "type": "response", "command": "failure", "success": false, "error": "expected failure"})
				return
			case "env":
				c["value"] = map[string]string{"agentDir": os.Getenv("PI_CODING_AGENT_DIR"), "session": os.Getenv("PI_SESSION_ID"), "kitty": os.Getenv("KITTY_WINDOW_ID"), "config": os.Getenv("MOGU_KEEP"), "tokenPresent": fmt.Sprint(os.Getenv("MOGU_TOKEN") != ""), "snapshotParent": os.Getenv("MOGU_PLUGIN_SNAPSHOT_PARENT")}
			}
			emit(map[string]any{"type": "response", "id": c["id"], "success": true, "data": map[string]any{"value": c["value"]}})
			if os.Getenv("MOGU_RPC_TEST_CHILD") == "once" {
				os.Exit(0)
			}
		})
	}
	wg.Wait()
	os.Exit(0)
}
func rpcFixtureClient(t *testing.T, child string, cfg Config) *Client {
	t.Helper()
	bin, err := os.Executable()
	require.NoError(t, err)
	cfg.Bin = bin
	cfg.Args = []string{"-test.run=^" + child + "$", "--"}
	c, err := Start(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func testClient(t *testing.T, mode string) *Client {
	t.Helper()
	t.Setenv("MOGU_RPC_TEST_CHILD", mode)
	return rpcFixtureClient(t, "TestRPCChild", Config{NoSession: true, AgentDir: t.TempDir()})
}

func readTestEvent(t *testing.T, ctx context.Context, c *Client) Event {
	t.Helper()
	select {
	case e := <-c.Events():
		require.NoError(t, e.Err)
		return e
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return Event{}
	}
}

func pipePeerClient(t *testing.T) *Client {
	t.Helper()
	inR, inW, err := os.Pipe()
	require.NoError(t, err)
	outR, outW, err := os.Pipe()
	require.NoError(t, err)
	c := &Client{
		stdin:      inW,
		stdout:     outR,
		writes:     make(chan *writeRequest),
		events:     make(chan Event),
		incoming:   make(chan Event),
		done:       make(chan struct{}),
		stop:       make(chan struct{}),
		readDone:   make(chan struct{}),
		stopWrites: make(chan struct{}),
		writeDone:  make(chan struct{}),
		stderrDone: make(chan struct{}),
		closeDone:  make(chan struct{}),
		pending:    make(map[string]pendingCall),
	}
	close(c.stderrDone)
	var peerWG sync.WaitGroup
	peerWG.Go(func() {
		defer outW.Close()
		defer inR.Close()
		scanner := bufio.NewScanner(inR)
		scanner.Buffer(make([]byte, 4096), 16<<20)
		var mu sync.Mutex
		var wg sync.WaitGroup
		emit := func(v any) { mu.Lock(); defer mu.Unlock(); _ = json.NewEncoder(outW).Encode(v) }
		for scanner.Scan() {
			var cmd map[string]any
			if json.Unmarshal(scanner.Bytes(), &cmd) != nil {
				return
			}
			wg.Go(func() {
				switch cmd["type"] {
				case "flood":
					for i := 0; i < 700; i++ {
						emit(map[string]any{"type": "future_event", "index": i, "text": "你好"})
					}
				case "native_messages":
					for _, kind := range []string{"message_start", "message_update", "message_end"} {
						emit(map[string]any{"type": kind, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "native message"}}}})
					}
				case "failure":
					emit(map[string]any{"id": cmd["id"], "type": "response", "command": "failure", "success": false, "error": "expected failure"})
					return
				}
				emit(map[string]any{"type": "response", "id": cmd["id"], "success": true, "data": map[string]any{"value": cmd["value"]}})
			})
		}
		wg.Wait()
	})
	go func() {
		peerWG.Wait()
		close(c.done)
	}()
	go c.writeLoop()
	go c.readLoop()
	go c.eventLoop()
	t.Cleanup(func() {
		c.closing.Store(true)
		c.closeOnce.Do(func() {
			close(c.stop)
			c.stopWritesOnce.Do(func() { close(c.stopWrites) })
			_ = inW.Close()
			<-c.done
			<-c.readDone
			<-c.writeDone
			close(c.closeDone)
		})
	})
	return c
}

func TestConcurrentCallsAndQueuedEvents(t *testing.T) {
	t.Parallel()
	c := pipePeerClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			raw, err := c.Call(ctx, map[string]any{"type": "echo", "value": i})
			if err != nil {
				t.Error(err)
				return
			}
			var v struct{ Value int }
			if json.Unmarshal(raw, &v) != nil || v.Value != i {
				t.Errorf("wrong response: %s for %d", raw, i)
			}
		})
	}
	wg.Wait()
	_, err := c.Call(ctx, map[string]any{"type": "flood"})
	require.NoError(t, err)
	for i := 0; i < 700; i++ {
		e := readTestEvent(t, ctx, c)
		var v struct {
			Index int
			Text  string
		}
		json.Unmarshal(e.Data, &v)
		require.Thatf(t, v.Index == i && v.Text == "你好", "bad event %s", e.Data)
	}
	_, err = c.Call(ctx, map[string]any{"type": "failure"})
	require.Thatf(t, err != nil && strings.Contains(err.Error(), "expected failure"), "missing RPC error: %v", err)
}
func TestNativeMessageObjectsAreEvents(t *testing.T) {
	t.Parallel()
	c := pipePeerClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := c.Call(ctx, map[string]any{"type": "native_messages"})
	require.NoError(t, err)
	for _, kind := range []string{"message_start", "message_update", "message_end"} {
		event := readTestEvent(t, ctx, c)
		var value struct {
			Type    string
			Message struct{ Role string }
		}
		err := json.Unmarshal(event.Data, &value)
		require.Thatf(t, err == nil && value.Type == kind && value.Message.Role == "assistant", "lost native message object: %s (%v)", event.Data, err)
	}
}

func TestNativeUIRequestsAreForwarded(t *testing.T) {
	t.Parallel()
	c := &Client{incoming: make(chan Event, 1)}
	for _, raw := range []string{
		`{"type":"extension_ui_request","method":"input","id":"a","title":"mogu:plugin-snapshot:v1:context"}`,
		`{"type":"extension_ui_request","method":"notify","message":"notice"}`,
	} {
		c.handleFrame([]byte(raw))
		require.That(t, len(c.incoming) == 1 && string((<-c.incoming).Data) == raw, raw)
	}
}

func TestEnvironmentIsolation(t *testing.T) {
	t.Setenv("PI_SESSION_ID", "parent")
	t.Setenv("KITTY_WINDOW_ID", "parent-pane")
	t.Setenv("MOGU_KEEP", "preserved")
	t.Setenv("MOGU_TOKEN", "fixture-only")
	t.Setenv("MOGU_PLUGIN_SNAPSHOT_PARENT", "stale")
	c := testClient(t, "normal")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := c.Call(ctx, map[string]any{"type": "env"})
	require.NoError(t, err)
	var v struct{ Value map[string]string }
	json.Unmarshal(raw, &v)
	require.Thatf(t, v.Value["session"] == "" && v.Value["kitty"] == "" && v.Value["config"] == "preserved" && v.Value["agentDir"] != "" && v.Value["tokenPresent"] == "false" && v.Value["snapshotParent"] == "", "environment: %s", raw)
}
func TestChildEnvironmentDropsParentNodeIPC(t *testing.T) {
	t.Setenv("NODE_CHANNEL_FD", "3")
	t.Setenv("NODE_CHANNEL_SERIALIZATION_MODE", "json")
	for _, entry := range childEnvironment("") {
		key, _, _ := strings.Cut(entry, "=")
		if key == "NODE_CHANNEL_FD" || key == "NODE_CHANNEL_SERIALIZATION_MODE" {
			t.Errorf("child inherited parent IPC variable %s", key)
		}
	}
}

func TestFinalResponseBeforeExit(t *testing.T) {
	c := testClient(t, "once")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := c.Call(ctx, map[string]any{"type": "echo", "value": "last"})
	require.Thatf(t, err == nil && strings.Contains(string(raw), "last"), "lost final response: %s %v", raw, err)
	<-c.done
	err = c.Send(context.Background(), map[string]any{"type": "echo"})
	require.That(t, err != nil, "send to exited child succeeded")
}

func TestInvalidExplicitExecutable(t *testing.T) {
	t.Setenv("PI_BIN", fmt.Sprintf("%s/missing", t.TempDir()))
	_, err := Start(Config{NoSession: true})
	require.That(t, err != nil, "invalid explicit PI_BIN silently ignored")
}
