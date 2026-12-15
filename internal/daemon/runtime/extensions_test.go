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
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

func TestExtensionRPCProcess(t *testing.T) {
	mode := os.Getenv("MOGU_EXTENSION_RPC_TEST")
	if mode == "" {
		return
	}
	name := extensionCommand
	if strings.HasPrefix(mode, "provider-") {
		name = "mogu-data-exampleOne_2"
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
				if mode == "template" || mode == "provider-template" {
					source = "prompt"
				}
				commands = append(commands, map[string]string{"name": name, "source": source})
			}
			data = map[string]any{"commands": commands}
			switch mode {
			case "provider-ambiguous":
				data = map[string]any{"commands": append(commands, map[string]string{"name": name, "source": "prompt"})}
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
			_ = json.Unmarshal([]byte(strings.TrimPrefix(command.Message, "/"+name+" ")), &request)
			response := map[string]any{"id": request.ID, "result": request.Params}
			switch request.Method {
			case "snapshot":
				response["result"] = map[string]int{"value": 42}
				if mode == "provider-rejected" {
					response = map[string]any{"id": request.ID, "error": map[string]string{"code": "denied", "message": "rejected"}}
				}
			case "example.error":
				response = map[string]any{"id": request.ID, "error": map[string]string{"code": "unavailable", "message": "not installed"}}
			case "example.exit":
				os.Exit(0)
			}
			if request.Method != "example.hang" && mode != "provider-hang" {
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
func TestPluginSnapshotDiscovery(t *testing.T) {
	for _, tc := range []struct {
		mode, id string
		absent   bool
	}{
		{"absent", "exampleOne_2", true},
		{"present", "exampleOne_2", true}, // ordinary bridge alone is not a provider
		{"provider-template", "exampleOne_2", true},
		{"provider-ambiguous", "exampleOne_2", false},
		{"provider-present", "exampleOne", true},
		{"catalog-commands-string", "exampleOne_2", false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			c, wire := extensionClient(t, tc.mode)
			data, err := c.PluginSnapshot(t.Context(), tc.id)
			require.That(t, data == nil && err != nil && errors.Is(err, ErrExtensionUnavailable) == tc.absent, data, err)
			raw, err := os.ReadFile(wire)
			require.NoError(t, err)
			require.That(t, strings.Contains(string(raw), `"type":"get_commands"`) && !strings.Contains(string(raw), `"type":"prompt"`), string(raw))
		})
	}
}

func TestPluginSnapshotFixedRequest(t *testing.T) {
	c, wire := extensionClient(t, "provider-present")
	for _, id := range []string{"", "X", "a.b", "/other", "a b", "a\n/other", strings.Repeat("a", 33)} {
		if _, err := c.PluginSnapshot(t.Context(), id); err == nil {
			t.Fatalf("accepted invalid ID %q", id)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := c.PluginSnapshot(ctx, "exampleOne_2")
	require.That(t, errors.Is(err, context.Canceled), err)
	data, err := c.PluginSnapshot(t.Context(), "exampleOne_2")
	require.NoError(t, err)
	require.That(t, string(data) == `{"value":42}`, string(data))
	raw, err := os.ReadFile(wire)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	require.That(t, len(lines) == 2 && strings.Contains(lines[0], `"type":"get_commands"`), string(raw))
	var prompt struct{ Type, Message string }
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &prompt))
	const prefix = "/mogu-data-exampleOne_2 "
	require.That(t, prompt.Type == "prompt" && strings.HasPrefix(prompt.Message, prefix), prompt)
	var body map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(prompt.Message, prefix)), &body))
	require.That(t, len(body) == 3 && strings.HasPrefix(string(body["id"]), `"goui-ext-`) &&
		string(body["method"]) == `"snapshot"` && string(body["params"]) == "null", prompt)
}

func TestPluginSnapshotRejectedAndTimeout(t *testing.T) {
	c, _ := extensionClient(t, "provider-rejected")
	data, err := c.PluginSnapshot(t.Context(), "exampleOne_2")
	var rejection *ExtensionError
	require.That(t, data == nil && errors.As(err, &rejection) && rejection.Code == "denied", data, err)

	hung, _ := extensionClient(t, "provider-hang")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, err = hung.PluginSnapshot(ctx, "exampleOne_2")
	require.That(t, errors.Is(err, context.DeadlineExceeded), err)
	hung.mu.Lock()
	pending := len(hung.extensionPending)
	hung.mu.Unlock()
	require.That(t, pending == 0, "pending snapshot leaked")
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
