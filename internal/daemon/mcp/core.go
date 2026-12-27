// Package mcp exposes host capabilities as session-scoped MCP tools. The host
// supplies each capability to the tool that needs it. A transport authenticates
// the caller and routes calls to the server for that opaque host session; an MCP
// connection and its protocol-level identifiers do not establish ownership.
package mcp

import (
	"context"
	"encoding/json"
	"errors"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Grant describes the capabilities enabled for one writer. Tools are the
// additional names allowed by the adapter; Ask is nil if questions are disabled.
type Grant struct {
	Ask   Host
	Tools []string
	Guard Guard
}

// Guard optionally correlates a tool with its native invocation. On success,
// use the returned context for the call and defer the cleanup function.
type Guard func(ctx context.Context, name string) (context.Context, func(), error)

// Tool is a reusable registration, bound once per host session by NewServer.
type Tool struct {
	name     string
	register func(*sdk.Server, string, Guard)
	Guard    Guard // optional, bound to this writer only
}

func (t Tool) Name() string { return t.name }

// Call identifies the host session and optionally reports progress to the caller.
type Call struct {
	Session string
	// Progress is nil unless requested. Report strictly increasing values
	// and stop reporting before the handler returns.
	Progress func(float64, string) error
}

type metaKey struct{}

// RequestInfo returns read-only, untrusted MCP metadata and the original
// arguments for correlation with native events. Neither is a credential.
func RequestInfo(ctx context.Context) (meta map[string]any, args json.RawMessage) {
	p, _ := ctx.Value(metaKey{}).(*sdk.CallToolParamsRaw)
	if p == nil {
		return nil, nil
	}
	return p.GetMeta(), p.Arguments
}

// Result carries readable text and an optional JSON object with the same data.
type Result struct {
	Text       string
	Structured any
}

// Handler receives validated input and may be invoked concurrently. Stop work
// promptly on context cancellation. Return only client-safe errors: their text
// is sent to the caller as a tool failure, not an internal diagnostic.
type Handler[In any] func(context.Context, Call, In) (Result, error)

// Use a plain error so the SDK reports a tool failure, not a protocol error.
func recoverToolPanic(err *error) {
	if recover() != nil {
		*err = errors.New("tool execution failed")
	}
}

// NewTool binds a handler and its captured host capability to each session.
// Returning nil from bind omits the tool entirely. The input schema must describe
// a JSON object; pass nil to infer it from In. Invalid schemas panic at registration.
func NewTool[In any](name, description string, inputSchema any, bind func(session string) Handler[In]) Tool {
	return Tool{name: name, register: func(server *sdk.Server, session string, guard Guard) {
		handle := bind(session)
		if handle == nil {
			return
		}
		def := &sdk.Tool{Name: name, Description: description, InputSchema: inputSchema}
		sdk.AddTool(server, def, func(ctx context.Context, req *sdk.CallToolRequest, in In) (_ *sdk.CallToolResult, _ any, err error) {
			defer recoverToolPanic(&err)
			call := Call{Session: session}
			switch token := req.Params.GetProgressToken().(type) {
			case string, float64, json.Number:
				call.Progress = func(value float64, message string) (err error) {
					defer recoverToolPanic(&err)
					return req.Session.NotifyProgress(ctx, &sdk.ProgressNotificationParams{
						ProgressToken: token, Progress: value, Message: message,
					})
				}
			}
			ctx = context.WithValue(ctx, metaKey{}, req.Params)
			if guard != nil {
				var done func()
				ctx, done, err = guard(ctx, name)
				if err != nil {
					return nil, nil, errors.New("inactive tool call")
				}
				defer done()
			}
			result, err := handle(ctx, call, in)
			if err != nil {
				return nil, nil, err
			}
			content := []sdk.Content{&sdk.TextContent{Text: result.Text}}
			return &sdk.CallToolResult{Content: content}, result.Structured, nil
		})
	}}
}

// NewServer builds the fixed tool list shared by all connections to one host
// session. The current revision uses discovery; the two handshake revisions
// negotiate at initialization and support ping.
func NewServer(session string, tools ...Tool) *sdk.Server {
	server := sdk.NewServer(&sdk.Implementation{Name: "mogu", Version: "1"}, &sdk.ServerOptions{
		SupportedProtocolVersions: []string{"2026-07-28", "2025-11-25", "2025-06-18"},
		Capabilities:              &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{}},
		SetCacheable: func(_ context.Context, _ sdk.Request, c *sdk.Cacheable) {
			c.CacheScope = "private"
		},
	})
	for _, tool := range tools {
		tool.register(server, session, tool.Guard)
	}
	return server
}
