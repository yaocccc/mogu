package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestExtensionRPCProcess(t *testing.T) {
	mode := os.Getenv("MOGU_EXTENSION_RPC_TEST")
	if mode == "" {
		return
	}
	output := json.NewEncoder(os.Stdout)
	wire, _ := os.OpenFile(os.Getenv("MOGU_EXTENSION_RPC_WIRE"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	defer wire.Close()
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		_, _ = fmt.Fprintln(wire, scanner.Text())
		var command struct{ ID, Type, Message string }
		_ = json.Unmarshal(scanner.Bytes(), &command)
		data := any(map[string]any{})
		switch command.Type {
		case "get_commands":
			commands := []map[string]string{}
			if mode != "absent" {
				source := "extension"
				if mode == "template" {
					source = "prompt"
				}
				commands = append(commands, map[string]string{"name": extensionCommand, "source": source})
			}
			data = map[string]any{"commands": commands}
			switch mode {
			case "catalog-object":
				data = map[string]any{}
			case "catalog-null":
				data = nil
			case "catalog-commands-null":
				data = map[string]any{"commands": nil}
			case "catalog-commands-string":
				data = map[string]any{"commands": "pi-ui-rpc"}
			}
		case "prompt":
			if mode == "absent" || mode == "template" || strings.HasPrefix(mode, "catalog-") {
				os.Exit(8)
			}
			var request struct {
				ID, Method string
				Params     json.RawMessage
			}
			_ = json.Unmarshal([]byte(strings.TrimPrefix(command.Message, "/"+extensionCommand+" ")), &request)
			response := map[string]any{"id": request.ID, "result": request.Params}
			switch request.Method {
			case "example.error":
				response = map[string]any{"id": request.ID, "error": map[string]string{"code": "unavailable", "message": "not installed"}}
			case "example.exit":
				os.Exit(0)
			}
			if request.Method != "example.hang" {
				raw, _ := json.Marshal(response)
				_ = output.Encode(map[string]any{"type": "extension_ui_request", "method": "notify", "message": extensionReplyPrefix + string(raw)})
			}
			if request.Method == "example.notice" {
				_ = output.Encode(map[string]any{"type": "extension_ui_request", "method": "notify", "message": "ordinary notification"})
			}
			data = map[string]string{"disposition": "handled"}
		}
		_ = output.Encode(map[string]any{"type": "response", "id": command.ID, "success": true, "data": data})
	}
	os.Exit(0)
}
func extensionClient(t *testing.T, mode string) (*Client, string) {
	t.Helper()
	root := t.TempDir()
	wire := filepath.Join(root, "wire")
	t.Setenv("MOGU_EXTENSION_RPC_TEST", mode)
	t.Setenv("MOGU_EXTENSION_RPC_WIRE", wire)
	executable, err := os.Executable()
	require.NoError(t, err)
	c, err := Start(Config{NoSession: true, Bin: executable, Args: []string{"-test.run=^TestExtensionRPCProcess$", "--"}, Cwd: root, AgentDir: root})
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c, wire
}

// Drive the native frame boundary without a child so a disappearing provider
// can leave an input unanswered through the full timeout under virtual time.
func snapshotOffer(c *Client, slot, plugin string) {
	c.handleFrame(fmt.Appendf(nil, `{"type":"extension_ui_request","method":"input","id":%q,"title":"mogu:plugin-snapshot:v1:%s"}`, slot, plugin))
}

func snapshotNotify(c *Client, n int, fields string) {
	message := fmt.Sprintf(`pi-ui:rpc:v1:{"id":"goui-ext-%d",%s}`, n, fields)
	c.handleFrame(fmt.Appendf(nil, `{"type":"extension_ui_request","method":"notify","message":%q}`, message))
}

func startSnapshot(t *testing.T, c *Client, ctx context.Context, slot string, n int) <-chan reply {
	t.Helper()
	done := make(chan reply, 1)
	go func() {
		data, err := c.PluginSnapshot(ctx, "exampleOne_2")
		done <- reply{data: data, err: err}
	}()
	synctest.Wait()
	require.That(t, len(c.writes) == 1, "expected exactly one response")
	w := <-c.writes
	w.result <- nil
	var command map[string]string
	require.NoError(t, json.Unmarshal(w.data, &command))
	want := fmt.Sprintf(`{"id":"goui-ext-%d","method":"snapshot","params":null}`, n)
	require.That(t, len(command) == 3 && command["type"] == "extension_ui_response" &&
		command["id"] == slot && command["value"] == want, string(w.data))
	return done
}

func TestPluginSnapshotResponseOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Client{writes: make(chan *writeRequest, 4), incoming: make(chan Event, 8)}
		ctx := t.Context()
		snapshotOffer(c, "old", "exampleOne_2")
		snapshotOffer(c, "new", "exampleOne_2") // reload supersedes old
		for _, id := range []string{"", "X", "a.b", "/other", "a b", "a\n/other", strings.Repeat("a", 33)} {
			_, err := c.PluginSnapshot(ctx, id)
			require.That(t, err != nil && !errors.Is(err, ErrExtensionUnavailable), id, err)
		}
		_, err := c.PluginSnapshot(ctx, "exampleOne")
		require.That(t, errors.Is(err, ErrExtensionUnavailable), err)
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		_, err = c.PluginSnapshot(cancelled, "exampleOne_2")
		require.That(t, errors.Is(err, context.Canceled) && len(c.writes) == 0, err)

		first := startSnapshot(t, c, ctx, "new", 1)
		_, err = c.PluginSnapshot(ctx, "exampleOne_2")
		require.That(t, errors.Is(err, ErrExtensionUnavailable), "slot reused", err)
		snapshotOffer(c, "next", "exampleOne_2")
		second := startSnapshot(t, c, ctx, "next", 2)
		snapshotNotify(c, 2, `"error":{"code":"denied","message":"rejected"}`)
		snapshotNotify(c, 1, `"result":{"value":42}`)
		var rejection *ExtensionError
		r := <-second
		require.That(t, r.data == nil && errors.As(r.err, &rejection) && rejection.Code == "denied", r)
		r = <-first
		require.NoError(t, r.err)
		require.That(t, string(r.data) == `{"value":42}`, string(r.data))
		require.That(t, len(c.incoming) == 0 && len(c.writes) == 0 && len(c.extensionPending) == 0)
	})
}

func TestPluginSnapshotDisappearanceAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Client{writes: make(chan *writeRequest, 4), incoming: make(chan Event, 8)}
		snapshotOffer(c, "stale", "exampleOne_2")
		start := time.Now()
		r := <-startSnapshot(t, c, t.Context(), "stale", 1)
		require.That(t, errors.Is(r.err, context.DeadlineExceeded) && time.Since(start) == 5*time.Second, r.err)
		_, err := c.PluginSnapshot(t.Context(), "exampleOne_2")
		require.That(t, errors.Is(err, ErrExtensionUnavailable) && len(c.writes) == 0, err)

		snapshotOffer(c, "reload", "exampleOne_2")
		ctx, cancel := context.WithCancel(t.Context())
		done := startSnapshot(t, c, ctx, "reload", 2)
		cancel()
		require.That(t, errors.Is((<-done).err, context.Canceled))
		snapshotOffer(c, "again", "exampleOne_2")
		done = startSnapshot(t, c, t.Context(), "again", 3)
		snapshotNotify(c, 1, `"result":1`)
		snapshotNotify(c, 2, `"result":2`)
		snapshotNotify(c, 3, `"result":3`)
		r = <-done
		require.That(t, r.err == nil && string(r.data) == "3", r)
		require.That(t, len(c.incoming) == 0 && len(c.writes) == 0 && len(c.extensionPending) == 0)
	})
}

func TestPluginSnapshotOnlyReservedInputsAreHidden(t *testing.T) {
	c := &Client{incoming: make(chan Event, maxSnapshotSlots+2)}
	for _, fields := range []string{
		`"method":"input","id":"a","title":"ordinary input"`,
		`"method":"confirm","id":"b","title":"mogu:plugin-snapshot:v1:context"`,
		`"method":"input","id":"c","title":"mogu:plugin-snapshot:v1:bad id"`,
		`"method":"input","id":"","title":"mogu:plugin-snapshot:v1:context"`,
		`"method":"input","id":"` + strings.Repeat("x", 129) + `","title":"mogu:plugin-snapshot:v1:context"`,
	} {
		raw := `{"type":"extension_ui_request",` + fields + "}"
		c.handleFrame([]byte(raw))
		require.That(t, len(c.incoming) == 1 && string((<-c.incoming).Data) == raw, raw)
	}
	require.That(t, len(c.snapshotSlots) == 0)
	for i := 0; i <= maxSnapshotSlots; i++ {
		snapshotOffer(c, fmt.Sprint(i), fmt.Sprintf("plugin%d", i))
	}
	snapshotOffer(c, "latest", "plugin0")
	require.That(t, len(c.incoming) == 0 && len(c.snapshotSlots) == maxSnapshotSlots && c.snapshotSlots["plugin0"] == "latest")
}

func TestExtensionRPCDiscoveryNeverPromptsWithoutBridge(t *testing.T) {
	for _, mode := range []string{"absent", "template"} {
		t.Run(mode, func(t *testing.T) {
			c, wire := extensionClient(t, mode)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, err := c.CallExtension(ctx, "example.echo", nil)
			require.Thatf(t, errors.Is(err, ErrExtensionUnavailable), "err=%v", err)
			raw, _ := os.ReadFile(wire)
			require.That(t, !strings.Contains(string(raw), `"type":"prompt"`), "sent unknown command")
		})
	}
}

// A malformed catalog cannot prove absence: callers (idle release) must treat
// it as unknown rather than fall back to the native idle signal.
func TestExtensionRPCMalformedCatalogIsNotAbsence(t *testing.T) {
	for _, mode := range []string{"catalog-object", "catalog-null", "catalog-commands-null", "catalog-commands-string"} {
		t.Run(mode, func(t *testing.T) {
			c, wire := extensionClient(t, mode)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, err := c.CallExtension(ctx, "example.echo", nil)
			require.Thatf(t, err != nil && !errors.Is(err, ErrExtensionUnavailable), "err=%v", err)
			raw, _ := os.ReadFile(wire)
			require.That(t, !strings.Contains(string(raw), `"type":"prompt"`), "sent unknown command")
		})
	}
}
func TestExtensionRPCCorrelatesConcurrentRepliesAndPreservesNotifications(t *testing.T) {
	c, _ := extensionClient(t, "present")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			raw, err := c.CallExtension(ctx, "example.echo", i)
			if err != nil || string(raw) != fmt.Sprint(i) {
				t.Errorf("reply %d: %s %v", i, raw, err)
			}
		}(i)
	}
	wg.Wait()
	_, err := c.CallExtension(ctx, "example.error", nil)
	require.Thatf(t, errors.Is(err, ErrExtensionUnavailable), "err=%v", err)
	_, err = c.CallExtension(ctx, "example.notice", nil)
	require.NoError(t, err)
	select {
	case event := <-c.Events():
		require.Thatf(t, strings.Contains(string(event.Data), "ordinary notification"), "event=%s", event.Data)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	c.mu.Lock()
	count := len(c.extensionPending)
	c.mu.Unlock()
	require.That(t, count == 0, "pending calls leaked")
}
func TestExtensionRPCCancellationAndExitCleanPending(t *testing.T) {
	for _, method := range []string{"example.hang", "example.exit"} {
		t.Run(method, func(t *testing.T) {
			c, _ := extensionClient(t, "present")
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			_, err := c.CallExtension(ctx, method, nil)
			require.That(t, err != nil, "expected failure")
			c.mu.Lock()
			count := len(c.extensionPending)
			c.mu.Unlock()
			require.That(t, count == 0, "pending calls leaked")
		})
	}
}
func TestExtensionReplyDoesNotConsumeUnrelatedMessages(t *testing.T) {
	c := &Client{}
	for _, raw := range []string{
		`{"type":"extension_ui_request","method":"notify","message":"ordinary"}`,
		`{"type":"extension_ui_request","method":"notify","message":"pi-ui:rpc:v1:{broken"}`,
		`{"type":"extension_ui_request","method":"notify","message":"pi-ui:rpc:v1:{\"id\":\"another-client\",\"result\":0}"}`,
	} {
		require.Thatf(t, !c.extensionReply([]byte(raw)), "consumed %s", raw)
	}
	// Our late cancelled response must not become a user-visible JSON notice.
	if !c.extensionReply([]byte(`{"type":"extension_ui_request","method":"notify","message":"pi-ui:rpc:v1:{\"id\":\"goui-ext-1\",\"result\":0}"}`)) {
		t.Fatal("late response leaked")
	}
}
