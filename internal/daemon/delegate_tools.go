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
	s := h.s
	tools := s.agentTools(h.logicalID, h.delegatedBy, req.Resume != nil)
	for _, tool := range tools {
		req.MCPTools = append(req.MCPTools, tool.Name())
	}
	req.IssueMCP = func(g mcp.Grant) (string, string, func(), error) {
		return s.mcp.issue(g, tools...)
	}
}

func (s *Server) agentTools(id, parent string, resume bool) []mcp.Tool {
	if id == "" {
		return nil
	}
	if parent != "" {
		type report struct {
			Message string `json:"message"`
		}
		return []mcp.Tool{agentTool("send_message", "Start work directly. Contact your parent only for blockers, scope conflicts, decisions, or critical findings. Never acknowledge, send progress, or repeat the final result: it goes back automatically. Finish concisely with findings, evidence, changes, checks and remaining issues. Leave user approvals and questionnaires to the user.", nil, func(ctx context.Context, in report) (any, error) {
			return s.messageParent(ctx, id, parent, in.Message)
		})}
	}

	var tools []mcp.Tool
	// Both the schema and the handler belong to this writer's grant.
	delegates := s.delegateSnapshot()
	if len(delegates) == 0 {
		// Existing children stay reachable even after removing the last profile.
		if !resume {
			return nil
		}
		if has, err := s.index.HasSubagents(s.ctx, id); err != nil || !has {
			return nil
		}
	} else {
		profiles := slices.Sorted(maps.Keys(delegates))
		var desc strings.Builder
		desc.WriteString("Profiles:")
		for _, name := range profiles {
			fmt.Fprintf(&desc, "\n%s: %s", name, delegates[name].Description)
		}
		schema := map[string]any{"type": "object", "additionalProperties": false, "required": []string{"profile", "title", "prompt"}, "properties": map[string]any{
			"profile":  map[string]any{"type": "string", "enum": profiles, "description": desc.String()},
			"title":    map[string]string{"type": "string", "description": "Provide a short, distinct, task-specific session name. Mogu displays it as the session alias."},
			"prompt":   map[string]string{"type": "string", "description": "Specify the goal, scope, constraints and acceptance checks. Avoid overlapping edits."},
			"worktree": map[string]string{"type": "boolean", "description": "Create a separate Git worktree instead of sharing the current directory."},
		}}
		tools = append(tools, agentTool("create_subagent", "Start a persistent subagent with a short, distinct title. Prefer send_message to reuse a suitable one; list_subagents if unsure. Results arrive automatically. Do not poll or resend on uncertain delivery. Resolve decisions within the user's instructions, verify results together and give one synthesis, not a running relay.", schema, func(ctx context.Context, in createAgent) (any, error) {
			return s.createSubagent(ctx, id, delegates, in)
		}))
	}
	return append(tools,
		agentTool("list_subagents", "Find a direct subagent to reuse when you don't know its ID or which one fits. Lists all direct subagents, including completed ones, with their latest dispatch and summary when available. Do not poll.", nil, func(ctx context.Context, _ struct{}) (any, error) {
			return s.listSubagents(ctx, id)
		}),
		agentTool("send_message", "Reuse a direct subagent by logicalId for related work. Specify scope and acceptance checks. Starts a turn or steers current work if supported; otherwise returns writer_busy. Do not resend on uncertain delivery.", nil, func(ctx context.Context, in agentMessage) (any, error) {
			return s.messageChild(ctx, id, in)
		}),
		agentTool("interrupt_subagent", "Stop the current delegated operation only. Supply both IDs from its receipt.", nil, func(ctx context.Context, in agentInterrupt) (any, error) {
			return s.interruptSubagent(ctx, id, in)
		}),
	)
}

func agentTool[T any](name, description string, schema any, run func(context.Context, T) (any, error)) mcp.Tool {
	return mcp.NewTool(name, description, schema, func(string) mcp.Handler[T] {
		return func(ctx context.Context, _ mcp.Call, in T) (mcp.Result, error) {
			v, err := run(ctx, in)
			if err != nil {
				// Don't leak native diagnostics, launch arguments or private paths.
				const fallback = "subagent request failed; check the target and delivery status before retrying"
				reason := routeReason(routeError(err), fallback)
				if op, ok := v.(proto.OperationStatus); ok {
					return mcp.Result{}, fmt.Errorf("%s: logicalId=%s operationId=%s check delivery status; do not resend", reason, op.LogicalID, op.OperationID)
				}
				return mcp.Result{}, errors.New(reason)
			}
			return mcp.Result{Text: string(marshal(v)), Structured: v}, nil
		}
	})
}
