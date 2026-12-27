package codex

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
)

func decodeMCPObject(raw json.RawMessage, dst any) bool {
	return len(raw) <= 128<<10 && native.DecodeUnique(context.Background(), raw, &struct{}{}) == nil && decodeStrict(raw, dst)
}

// Correlate all three transports without retaining prompts on open calls.
type mcpInput struct {
	name   string
	digest [sha256.Size]byte
}

func decodeMCPInput(name string, raw json.RawMessage, tools []string) *mcpInput {
	if !slices.Contains(tools, name) || len(raw) > 128<<10 {
		return nil
	}
	if name == "ask_question" {
		if decodeMCPQuestions(raw) == nil {
			return nil
		}
	} else if fsutil.UniqueObjects(context.Background(), raw) != nil {
		return nil
	}
	digest, err := fsutil.CanonicalJSONDigest(raw, true)
	if err != nil {
		return nil
	}
	return &mcpInput{name, digest}
}

// Codex 0.177.1 sends no item ID. Only tool_params describes the call;
// display fields and the offered persistence choices grant nothing.
func decodeMCPApproval(raw json.RawMessage, server string, tools []string) (thread, turn string, input *mcpInput, ok bool) {
	var p struct {
		ThreadID      string          `json:"threadId"`
		TurnID        string          `json:"turnId"`
		ServerName    string          `json:"serverName"`
		EnvironmentID *string         `json:"environmentId"`
		Mode          string          `json:"mode"`
		Message       json.RawMessage `json:"message"`
		Meta          struct {
			Kind        string          `json:"codex_approval_kind"`
			Persist     []string        `json:"persist"`
			Tool        string          `json:"tool_name"`
			Description json.RawMessage `json:"tool_description"`
			Params      json.RawMessage `json:"tool_params"`
			Display     json.RawMessage `json:"tool_params_display"`
		} `json:"_meta"`
		Schema struct {
			Type       string    `json:"type"`
			Properties *struct{} `json:"properties"`
		} `json:"requestedSchema"`
	}
	if server == "" || !decodeMCPObject(raw, &p) || p.ServerName != server || p.EnvironmentID != nil ||
		!valid(p.ThreadID) || !valid(p.TurnID) || p.Mode != "form" ||
		p.Meta.Kind != "mcp_tool_call" ||
		p.Schema.Type != "object" || p.Schema.Properties == nil {
		return "", "", nil, false
	}
	input = decodeMCPInput(p.Meta.Tool, p.Meta.Params, tools)
	if input == nil {
		return "", "", nil, false
	}
	return p.ThreadID, p.TurnID, input, true
}

// Keep exact argument keys, JSON types and field presence for all three
// transports. In particular an omitted multiSelect is not an explicit false.
// The HTTP tool enforces the full schema and size limits.
type mcpQuestions []map[string]any

func decodeMCPQuestions(raw json.RawMessage) mcpQuestions {
	var args map[string]mcpQuestions
	if len(raw) > 128<<10 || native.DecodeUnique(context.Background(), raw, &args) != nil ||
		len(args) != 1 || len(args["questions"]) == 0 {
		return nil
	}
	for _, q := range args["questions"] {
		text, _ := q["question"].(string)
		if strings.TrimSpace(text) == "" {
			return nil
		}
		for key, value := range q {
			switch key {
			case "question", "label":
				if _, ok := value.(string); !ok {
					return nil
				}
			case "multiSelect":
				if _, ok := value.(bool); !ok {
					return nil
				}
			case "options":
				options, ok := value.([]any)
				if !ok {
					return nil
				}
				for _, option := range options {
					if _, ok := option.(string); !ok {
						return nil
					}
				}
			default:
				return nil
			}
		}
	}
	return args["questions"]
}
