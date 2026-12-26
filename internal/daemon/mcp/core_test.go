package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func coreClient(t *testing.T, server *sdk.Server, version string, opts *sdk.ClientOptions) *sdk.ClientSession {
	t.Helper()
	a, b := sdk.NewInMemoryTransports()
	ss, err := server.Connect(t.Context(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, opts)
	cs, err := client.Connect(t.Context(), b, &sdk.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func TestCoreNegotiation(t *testing.T) {
	t.Parallel()
	server := NewServer("one")
	for _, tt := range []struct{ offer, want string }{
		{"2026-07-28", "2026-07-28"},
		{"2025-11-25", "2025-11-25"},
		{"2025-06-18", "2025-06-18"},
		{"2025-03-26", "2025-11-25"},
	} {
		t.Run(tt.offer, func(t *testing.T) {
			cs := coreClient(t, server, tt.offer, nil)
			init := cs.InitializeResult()
			if init.ProtocolVersion != tt.want {
				t.Errorf("negotiated %s, want %s", init.ProtocolVersion, tt.want)
			}
			caps := init.Capabilities
			if caps.Tools == nil || caps.Tools.ListChanged || caps.Logging != nil || caps.Prompts != nil || caps.Resources != nil {
				t.Errorf("unexpected capabilities: %+v", caps)
			}
			// Only the handshake revisions define ping.
			if tt.want != "2026-07-28" {
				if err := cs.Ping(t.Context(), nil); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestCoreSessionBinding(t *testing.T) {
	t.Parallel()
	type input struct {
		Value string `json:"value"`
	}
	schema := json.RawMessage(`{"type":"object","properties":{"value":{"type":"string","minLength":2}},"required":["value"]}`)
	tool := NewTool("echo", "Echo a value", schema, func(session string) Handler[input] {
		if session != "allowed" {
			return nil
		}
		return func(ctx context.Context, call Call, in input) (Result, error) {
			if call.Progress != nil {
				return Result{}, errors.New("unexpected progress callback")
			}
			return Result{Text: call.Session + ":" + in.Value, Structured: in}, nil
		}
	})
	ctx := t.Context()
	allowed := coreClient(t, NewServer("allowed", tool), "2026-07-28", nil)
	hidden := coreClient(t, NewServer("hidden", tool), "2026-07-28", nil)
	list, err := allowed.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 1 || list.Tools[0].Name != "echo" || list.Tools[0].Description != "Echo a value" {
		t.Fatalf("available tools = %+v, err = %v", list, err)
	}
	if list.CacheScope != "private" {
		t.Errorf("session-specific tools may be shared: cacheScope = %s", list.CacheScope)
	}
	list, err = hidden.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 0 {
		t.Fatalf("unavailable tools = %+v, err = %v", list, err)
	}

	params := &sdk.CallToolParams{Name: "echo", Arguments: input{Value: "hello"}}
	_, err = hidden.CallTool(ctx, params)
	var rpcErr *jsonrpc.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != jsonrpc.CodeInvalidParams {
		t.Fatalf("calling hidden tool should be an unknown tool protocol error: %v", err)
	}
	res, err := allowed.CallTool(ctx, params)
	if err != nil || res.IsError || len(res.Content) != 1 {
		t.Fatalf("call = %+v, err = %v", res, err)
	}
	msg, ok := res.Content[0].(*sdk.TextContent)
	obj, isObject := res.StructuredContent.(map[string]any)
	if !ok || msg.Text != "allowed:hello" || !isObject || obj["value"] != "hello" {
		t.Fatalf("unexpected content: %+v, %+v", msg, obj)
	}
	params.Arguments = input{Value: "x"}
	if res, err := allowed.CallTool(ctx, params); err != nil || !res.IsError {
		t.Fatalf("schema violation should be a tool error: %+v, %v", res, err)
	}
}

func TestCoreHandlerPanic(t *testing.T) {
	t.Parallel()
	type input struct {
		Fail bool `json:"fail"`
	}
	tool := NewTool("run", "Run", nil, func(string) Handler[input] {
		return func(_ context.Context, _ Call, in input) (Result, error) {
			if in.Fail {
				panic(&jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "fake handler detail"})
			}
			return Result{Text: "done"}, nil
		}
	})
	cs := coreClient(t, NewServer("one", tool), "2026-07-28", nil)
	params := &sdk.CallToolParams{Name: "run", Arguments: input{Fail: true}}
	res, err := cs.CallTool(t.Context(), params)
	if err != nil || !res.IsError || len(res.Content) != 1 || res.StructuredContent != nil {
		t.Fatalf("expected a tool error, got %+v, err = %v", res, err)
	}
	if msg, ok := res.Content[0].(*sdk.TextContent); !ok || msg.Text != "tool execution failed" {
		t.Fatalf("unexpected error content: %+v", res.Content)
	}
	params.Arguments = input{}
	res, err = cs.CallTool(t.Context(), params)
	if err != nil || res.IsError || len(res.Content) != 1 || res.Content[0].(*sdk.TextContent).Text != "done" {
		t.Fatalf("call after panic = %+v, err = %v", res, err)
	}
}

func TestCoreProgressPanic(t *testing.T) {
	t.Parallel()
	tool := NewTool("notify", "Report progress", nil, func(string) Handler[struct{}] {
		return func(_ context.Context, call Call, _ struct{}) (Result, error) {
			reported := make(chan error, 1)
			go func() { reported <- call.Progress(1, "started") }()
			if err := <-reported; err == nil || err.Error() != "tool execution failed" {
				return Result{}, errors.New("expected safe progress error")
			}
			return Result{Text: "answer"}, nil
		}
	})
	server := NewServer("one", tool)
	server.AddSendingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			if method == "notifications/progress" {
				panic("fake progress detail")
			}
			return next(ctx, method, req)
		}
	})
	cs := coreClient(t, server, "2026-07-28", nil)
	params := &sdk.CallToolParams{Name: "notify", Meta: sdk.Meta{"progressToken": "job"}}
	res, err := cs.CallTool(t.Context(), params)
	if err != nil || res.IsError || len(res.Content) != 1 || res.Content[0].(*sdk.TextContent).Text != "answer" {
		t.Fatalf("call after progress failure = %+v, err = %v", res, err)
	}
}

func TestCoreProgress(t *testing.T) {
	t.Parallel()
	tool := NewTool("notify", "Report progress", nil, func(string) Handler[struct{}] {
		return func(_ context.Context, call Call, _ struct{}) (Result, error) {
			if call.Progress == nil {
				return Result{}, errors.New("missing progress callback")
			}
			return Result{Text: "done"}, call.Progress(1, "started")
		}
	})
	updates := make(chan *sdk.ProgressNotificationParams, 2)
	cs := coreClient(t, NewServer("one", tool), "2026-07-28", &sdk.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, req *sdk.ProgressNotificationClientRequest) {
			updates <- req.Params
		},
	})
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for _, token := range []any{"job", float64(0)} {
		params := &sdk.CallToolParams{Name: "notify", Meta: sdk.Meta{"progressToken": token}}
		if res, err := cs.CallTool(ctx, params); err != nil || res.IsError {
			t.Fatalf("call = %+v, err = %v", res, err)
		}
		select {
		case p := <-updates:
			if p.ProgressToken != token || p.Progress != 1 || p.Message != "started" {
				t.Fatalf("unexpected progress for token %v: %+v", token, p)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
