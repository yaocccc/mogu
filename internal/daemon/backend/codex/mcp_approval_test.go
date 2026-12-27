package codex

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const mcpApprovalForm = `{
	"threadId":"thread", "turnId":"turn", "serverName":"mogu-1", "environmentId":null,
	"mode":"form", "_meta":{
		"codex_approval_kind":"mcp_tool_call", "persist":["session","always"],
		"tool_name":"ask_question", "tool_description":"Ask the user",
		"tool_params":{"questions":[{"question":"Color?"}]},
		"tool_params_display":[{"name":"questions","value":[{"question":"Color?"}],"display_name":"questions"}]
	},
	"message":"Allow ask_question?", "requestedSchema":{"type":"object","properties":{}}
}`

func TestDecodeMCPApproval(t *testing.T) {
	for _, raw := range []string{
		mcpApprovalForm,
		strings.NewReplacer(`"environmentId":null,`, "", `"value":[{"question":"Color?"}]`, `"value":{"other":true}`).Replace(mcpApprovalForm),
	} {
		tools := []string{"ask_question"}
		want := decodeMCPInput("ask_question", []byte(`{"questions":[{"question":"Color?"}]}`), tools)
		thread, turn, qs, ok := decodeMCPApproval(json.RawMessage(raw), "mogu-1", tools)
		if !ok || thread != "thread" || turn != "turn" || !reflect.DeepEqual(qs, want) {
			t.Fatalf("decoded %q %q %+v ok=%v", thread, turn, qs, ok)
		}
	}
}

func TestDecodeMCPApprovalRejects(t *testing.T) {
	for _, tc := range []struct{ name, old, replacement string }{
		{"other server", `"mogu-1"`, `"MOGU-1"`},
		{"missing thread", `"threadId":"thread",`, ``},
		{"invalid turn", `"turn"`, `"bad\nturn"`},
		{"duplicate", `"threadId":`, `"ThreadID":"other","threadId":`},
		{"environment", `null`, `"local"`},
		{"mode", `"form"`, `"url"`},
		{"generic form", `"codex_approval_kind":"mcp_tool_call",`, ``},
		{"other kind", `"mcp_tool_call"`, `"permissions"`},
		{"qualified tool", `"ask_question"`, `"mcp__mogu-1__ask_question"`},
		{"display only", `"tool_params":{"questions":[{"question":"Color?"}]},`, ``},
		{"extra argument", `"tool_params":{`, `"tool_params":{"grant":true,`},
		{"scope", `"mode":`, `"itemId":"item","mode":`},
		{"metadata scope", `"_meta":{`, `"_meta":{"grantRoot":"/",`},
		{"persist selection", `["session","always"]`, `"always"`},
		{"schema type", `"object"`, `"string"`},
		{"missing properties", `,"properties":{}`, ``},
		{"null properties", `{}`, `null`},
		{"input", `{}`, `{"name":{"type":"string"}}`},
		{"schema extension", `"properties":{}`, `"properties":{},"required":["name"]`},
		{"oversize", `Allow`, strings.Repeat("x", 128<<10)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := strings.Replace(mcpApprovalForm, tc.old, tc.replacement, 1)
			if raw == mcpApprovalForm || !json.Valid([]byte(raw)) {
				t.Fatal("bad test mutation")
			}
			if thread, turn, qs, ok := decodeMCPApproval(json.RawMessage(raw), "mogu-1", []string{"ask_question"}); ok || thread != "" || turn != "" || qs != nil {
				t.Fatalf("decoded %q %q %+v ok=%v", thread, turn, qs, ok)
			}
		})
	}
	raw := strings.Replace(mcpApprovalForm, `"mogu-1"`, `""`, 1)
	if _, _, _, ok := decodeMCPApproval(json.RawMessage(raw), "", []string{"ask_question"}); ok {
		t.Fatal("accepted unconfigured server")
	}
}

func TestDecodeMCPQuestions(t *testing.T) {
	raw := `{"questions":[{"question":"Pick","label":"A","options":["x","y"],"multiSelect":true},{"question":"Why?"}]}`
	want := mcpQuestions{{"question": "Pick", "label": "A", "options": []any{"x", "y"}, "multiSelect": true}, {"question": "Why?"}}
	if got := decodeMCPQuestions(json.RawMessage(raw)); !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded %+v", got)
	}
	for _, bad := range []string{
		`{}`, `{"questions":[]}`, `{"questions":null}`, `{"questions":[null]}`,
		`{"questions":[{"question":"Q"},{}]}`, `{"questions":[{"question":" "}]}`,
		`{"questions":[{"question":"Q","question":"X"}]}`,
		`{"questions":[{"question":"Q","secret":true}]}`,
		`{"questions":[{"question":"Q","multiSelect":"yes"}]}`,
		`{"questions":[{"question":"Q","multiSelect":null}]}`,
		`{"questions":[{"question":"Q","options":[null]}]}`,
		`{"questions":[{"question":"Q","Label":"X"}]}`,
		`{"Questions":[{"question":"Q"}]}`,
		raw + `{}`, strings.Repeat(" ", 128<<10) + raw,
	} {
		if got := decodeMCPQuestions(json.RawMessage(bad)); got != nil {
			t.Errorf("unexpected questions: %+v", got)
		}
	}
}
