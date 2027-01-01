package daemon

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/mcp"
	"github.com/yaocccc/mogu/internal/proto"
)

var errInvalidAgentArguments = &proto.Error{Code: proto.CodeBadRequest, Reason: "invalid_arguments", Message: "invalid subagent arguments"}

type createAgent struct {
	Profile  string `json:"profile"`
	Title    string `json:"title"`
	Prompt   string `json:"prompt"`
	Worktree bool   `json:"worktree,omitempty"`
}

type agentMessage struct {
	To      string `json:"to" jsonschema:"Logical ID of a direct, non-archived subagent."`
	Message string `json:"message" jsonschema:"Task or guidance for your current dispatch. Include constraints and checks."`
}

// Only the parent's MCP receipt exposes the selected intent. A steer has its
// own delivery ID, never a new dispatch credential.
type agentReceipt struct {
	proto.OperationStatus
	Action         string `json:"action"`
	WorktreeNotice string `json:"worktreeNotice,omitempty"`
}

func receiptOf(op catalog.Operation) *agentReceipt {
	action := "dispatch"
	if op.Intent == "steer" {
		action = "steer"
	}
	return &agentReceipt{OperationStatus: statusOf(op), Action: action}
}

// Receipt recovery must not open a writer, read history or clear a fence.
func (s *Server) delegatedReceipt(ctx context.Context, parent, id string) (subagentList, error) {
	op, err := s.index.DelegatedOperation(ctx, parent, id)
	if errors.Is(err, sql.ErrNoRows) {
		return subagentList{}, catalog.ErrOwnership
	}
	if err != nil {
		return subagentList{}, err
	}
	op.Route, op.Receipt, op.Thinking = "", "", ""
	return subagentList{Subagents: []subagentInfo{}, Receipt: receiptOf(op)}, nil
}

type agentDispatch struct {
	LogicalID   string `json:"logicalId" jsonschema:"Logical ID of the direct subagent."`
	OperationID string `json:"operationId" jsonschema:"Primary dispatch operationId from lastDispatch or the original dispatch. Never use a steer ID."`
}

// Keep orchestration guidance on the parent tools. A child has its own
// send_message definition, and a resumed parent may only be able to reuse.
const createSubagentDescription = "Start a persistent subagent with a short, distinct title. " +
	"Look for parallel investigations, disjoint changes or an independent review. Keep small or tightly coupled tasks local. " +
	"Follow the user's latest permissions, pauses and scope limits. A plan is not authorization. " +
	"Reuse a suitable subagent via send_message; check list_subagents if unsure. For review choose a fresh reviewer who did not implement the change. " +
	"Results arrive automatically. Do not poll or resend on uncertain delivery. Verify and integrate the work, then give the user one synthesis."

const reuseSubagentDescription = "Reuse a non-archived direct subagent by logicalId for related work. Specify the goal, read-only or exclusive write scope, and acceptance checks. " +
	"Do not edit or reassign an active writer's files. Respect pauses and pending approvals. " +
	"Starts a turn or steers your active dispatch if supported; user turns return writer_busy. A steer is not a new dispatch. Do not resend on uncertain delivery."

const archiveSubagentDescription = "Keep subagents available for reuse by default, even after a subtask or review finishes. " +
	"Consider archiving a settled direct subagent only when the user's overall request is complete and you are sure no follow-up is needed. " +
	"First verify and integrate the result. Use its logicalId and latest primary operationId. Never archive by age or idle status alone. " +
	"History and worktree remain; only the user can restore it for reuse."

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
			Message string `json:"message" jsonschema:"Blocker, scope conflict, decision, or critical finding for your parent."`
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
			"prompt":   map[string]string{"type": "string", "description": "Give the goal, context, constraints, acceptance checks and evidence to return. Profiles describe preferences, not instructions or permissions. Assign read-only work or exclusive paths; do not edit or reassign them while the writer is active."},
			"worktree": map[string]string{"type": "boolean", "description": "Share the current directory by default. Use only when authorized to create a persistent Git worktree and branch at HEAD. Uncommitted changes are not copied. No automatic merge or cleanup."},
		}}
		tools = append(tools, agentTool("create_subagent", createSubagentDescription, schema, func(ctx context.Context, in createAgent) (any, error) {
			return s.createSubagent(ctx, id, delegates, in)
		}))
	}
	// The SDK validates scalar types (including rejecting null). Keep the keys
	// so even an explicit false counts as a list option for receipt lookup.
	listSchema := map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]map[string]string{
		"logicalId":       {"type": "string", "description": "Filter by one direct subagent's logicalId."},
		"compact":         {"type": "boolean", "description": "Status and lastDispatch without result summaries or model lookup. Reads no history."},
		"operationId":     {"type": "string", "description": "Check one uncertain dispatch or steer by its original operationId. Use alone. Missing is not proof of non-delivery; never resend."},
		"includeArchived": {"type": "boolean", "description": "Include archived subagents for reference only."},
	}}
	return append(tools,
		agentTool("list_subagents", "Find a direct subagent to reuse, or check an uncertain delivery once by operationId. Pending work (pending: true) can outlast a completed lastDispatch. Do not poll or resend.", listSchema, func(ctx context.Context, in map[string]any) (any, error) {
			if opID, ok := in["operationId"].(string); ok {
				if len(in) != 1 || strings.TrimSpace(opID) == "" {
					return nil, errInvalidAgentArguments
				}
				return s.delegatedReceipt(ctx, id, opID)
			}
			opts := agentList{Compact: in["compact"] == true, IncludeArchived: in["includeArchived"] == true}
			if target, ok := in["logicalId"].(string); ok {
				if strings.TrimSpace(target) == "" {
					return nil, errInvalidAgentArguments
				}
				opts.LogicalID = &target
			}
			return s.listSubagents(ctx, id, opts)
		}),
		agentTool("send_message", reuseSubagentDescription, nil, func(ctx context.Context, in agentMessage) (any, error) {
			return s.messageChild(ctx, id, in)
		}),
		agentTool("interrupt_subagent", "Interrupt only the current dispatch using its logicalId and operationId. A request does not prove the writer has stopped.", nil, func(ctx context.Context, in agentDispatch) (any, error) {
			return s.interruptSubagent(ctx, id, in)
		}),
		agentTool("archive_subagent", archiveSubagentDescription, nil, func(ctx context.Context, in agentDispatch) (any, error) {
			return s.archiveSubagent(ctx, id, in)
		}),
	)
}

func agentTool[T any](name, description string, schema any, run func(context.Context, T) (any, error)) mcp.Tool {
	return mcp.NewTool(name, description, schema, func(string) mcp.Handler[T] {
		return func(ctx context.Context, _ mcp.Call, in T) (mcp.Result, error) {
			v, err := run(ctx, in)
			if err != nil {
				return mcp.Result{}, agentToolError(name, v, err)
			}
			return mcp.Result{Text: string(marshal(v)), Structured: v}, nil
		}
	})
}

// Only expose stable reasons, never native diagnostics, launch arguments or private paths.
func agentToolError(name string, v any, err error) error {
	reason := routeReason(routeError(err), "")
	switch {
	case errors.Is(err, errWorktreeUnknown):
		return errors.New("worktree_unknown; Git worktree and branch creation outcome unknown; ask the user to inspect; do not resend")
	case errors.Is(err, errWorktreeAddFailed):
		return errors.New("worktree_create_failed; ask the user to inspect and remove manually if needed; do not resend")
	case errors.Is(err, errAgentWorktreeKept):
		reason = cmp.Or(reason, "subagent_create_failed") + "; " + errAgentWorktreeKept.Error()
		if v == nil {
			reason += "; check status and do not resend"
		}
	case errors.Is(err, catalog.ErrOwnership):
		if name == "list_subagents" {
			return errors.New("subagent_not_found; check the original operationId; a missing receipt does not prove non-delivery; do not resend")
		}
		return errors.New("subagent_not_found; check the direct subagent's logicalId")
	case reason == "stale_operation":
		reason += "; no matching dispatch for this request"
	case reason == "writer_busy" && name == "interrupt_subagent":
		reason += "; if the subagent stays busy, ask the user to open it and press Stop to recover pending input"
	case reason == "writer_busy":
		reason += "; wait for the current work to finish"
	case reason == "subagent_archived":
		reason += "; only the user can restore this subagent"
	case reason == "invalid_arguments":
		reason += "; check required fields and non-blank values"
	case reason == "":
		reason = "subagent request failed; check the target and delivery status; do not resend"
	}
	// The submit route already classifies lost receipts. Only parents can look them up.
	hint := "check delivery status"
	if receipt, parent := v.(*agentReceipt); parent {
		v = receipt.OperationStatus
		hint = "check list_subagents with operationId alone"
	}
	if op, ok := v.(proto.OperationStatus); ok {
		return fmt.Errorf("%s: logicalId=%s operationId=%s %s; do not resend", reason, op.LogicalID, op.OperationID, hint)
	}
	return errors.New(reason)
}
