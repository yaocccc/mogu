package daemon

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/mcp"
	"github.com/yaocccc/mogu/internal/proto"
)

type createAgent struct {
	Profile  string `json:"profile"`
	Title    string `json:"title"`
	Prompt   string `json:"prompt"`
	Worktree bool   `json:"worktree,omitempty"`
}

type agentMessage struct {
	To      string `json:"to"`
	Message string `json:"message"`
}

type agentInterrupt struct {
	LogicalID   string `json:"logicalId"`
	OperationID string `json:"operationId"`
}

// The writer grant, not arguments or MCP metadata, identifies the caller.
// Capture the role before opening the writer, including for a private draft.
func (h *handle) bindWriterTools(req *driver.OpenRequest) {
	s, id, parent := h.s, h.logicalID, h.delegatedBy
	req.IssueMCP = s.mcp.issue
	if id == "" {
		return
	}
	if parent == "" && len(s.cfg.Delegates) == 0 {
		if req.Resume == nil {
			return
		}
		if children, _ := s.index.Subagents(s.ctx, id); len(children) == 0 {
			return
		}
	}
	for _, tool := range s.agentTools(id, parent, nil) {
		req.MCPTools = append(req.MCPTools, tool.Name())
	}
	req.IssueMCP = func(g mcp.Grant) (string, string, func(), error) {
		return s.mcp.issueTools(g, s.agentTools(id, parent, g.Guard)...)
	}
}

func (s *Server) agentTools(id, parent string, guard mcp.Guard) []mcp.Tool {
	var tools []mcp.Tool
	if parent != "" {
		type report struct {
			Message string `json:"message"`
		}
		tools = append(tools, agentTool(guard, "send_message", "Send a message to your parent. Your final result is reported automatically.", nil, func(ctx context.Context, in report) (any, error) {
			return s.messageParent(ctx, id, parent, in.Message, 0)
		}))
	} else {
		if len(s.cfg.Delegates) != 0 {
			profiles := slices.Sorted(maps.Keys(s.cfg.Delegates))
			var desc strings.Builder
			desc.WriteString("Profiles:")
			for _, name := range profiles {
				fmt.Fprintf(&desc, "\n%s: %s", name, s.cfg.Delegates[name].Description)
			}
			schema := map[string]any{"type": "object", "additionalProperties": false, "required": []string{"profile", "title", "prompt"}, "properties": map[string]any{
				"profile":  map[string]any{"type": "string", "enum": profiles, "description": desc.String()},
				"title":    map[string]string{"type": "string"},
				"prompt":   map[string]string{"type": "string"},
				"worktree": map[string]string{"type": "boolean", "description": "Create a separate Git worktree instead of sharing the current directory."},
			}}
			tools = append(tools, agentTool(guard, "create_subagent", "Start a persistent subagent asynchronously. Its result arrives automatically; do not poll or resend on uncertain delivery.", schema, func(ctx context.Context, in createAgent) (any, error) {
				return s.createSubagent(ctx, id, in)
			}))
		}
		tools = append(tools,
			agentTool(guard, "list_subagents", "Recover your direct subagents, including finished ones, and their latest dispatch. Do not poll.", nil, func(ctx context.Context, _ struct{}) (any, error) {
				return s.listSubagents(ctx, id)
			}),
			agentTool(guard, "send_message", "Send a message to one of your direct subagents by logicalId (to). This starts a turn or steers current work.", nil, func(ctx context.Context, in agentMessage) (any, error) {
				return s.messageChild(ctx, id, in)
			}),
			agentTool(guard, "interrupt_subagent", "Stop the current delegated operation only. Supply both IDs from its receipt.", nil, func(ctx context.Context, in agentInterrupt) (any, error) {
				return s.interruptSubagent(ctx, id, in)
			}),
		)
	}
	return tools
}

func agentTool[T any](guard mcp.Guard, name, description string, schema any, run func(context.Context, T) (any, error)) mcp.Tool {
	return mcp.NewTool(name, description, schema, func(string) mcp.Handler[T] {
		return func(ctx context.Context, _ mcp.Call, in T) (mcp.Result, error) {
			if guard != nil {
				var done func()
				var err error
				ctx, done, err = guard(ctx, name)
				if err != nil {
					return mcp.Result{}, errors.New("inactive tool call")
				}
				defer done()
			}
			v, err := run(ctx, in)
			if err != nil {
				// Don't leak native diagnostics, launch arguments or private paths.
				var p *proto.Error
				if errors.As(routeError(err), &p) && p.Reason != "" {
					return mcp.Result{}, errors.New(p.Reason)
				}
				return mcp.Result{}, errors.New("subagent request failed; check the target and delivery status before retrying")
			}
			return mcp.Result{Text: string(marshal(v)), Structured: v}, nil
		}
	})
}
