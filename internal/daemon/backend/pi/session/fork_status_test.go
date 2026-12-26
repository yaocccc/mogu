package session

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func forkStatusSnapshot(t *testing.T, middle ...map[string]any) json.RawMessage {
	t.Helper()
	messages := []map[string]any{{"role": "user", "content": "selected"}}
	messages = append(messages, middle...)
	messages = append(messages, map[string]any{"role": "user", "content": "later"})
	entries := []map[string]any{}
	var parent any
	for i, message := range messages {
		id := string(rune('a' + i))
		entries = append(entries, map[string]any{"type": "message", "id": id, "parentId": parent, "message": message})
		parent = id
	}
	raw, err := json.Marshal(map[string]any{"entries": entries, "leafId": parent})
	require.NoError(t, err)
	return raw
}

func TestForkReplyCompletion(t *testing.T) {
	t.Parallel()
	assistant := func(reason string) map[string]any {
		return map[string]any{"role": "assistant", "content": "answer", "stopReason": reason}
	}
	tool := map[string]any{"role": "assistant", "content": []map[string]any{{"type": "toolCall", "id": "tool", "name": "read", "arguments": map[string]any{}}}, "stopReason": "toolUse"}
	result := map[string]any{"role": "toolResult", "toolCallId": "tool", "content": "done"}
	for _, tc := range []struct {
		name     string
		messages []map[string]any
		complete bool
	}{
		{"no-reply", nil, false},
		{"stop", []map[string]any{assistant("stop")}, true},
		{"length", []map[string]any{assistant("length")}, true},
		{"missing-stop", []map[string]any{assistant("")}, false},
		{"error", []map[string]any{assistant("error")}, false},
		{"aborted", []map[string]any{assistant("aborted")}, false},
		{"toolUse", []map[string]any{tool}, false},
		{"tool-result-only", []map[string]any{tool, result}, false},
		{"tool-unresolved", []map[string]any{tool, assistant("stop")}, false},
		{"tool-finished", []map[string]any{tool, result, assistant("stop")}, true},
		{"late-error", []map[string]any{assistant("stop"), assistant("error")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := forkStatusSnapshot(t, tc.messages...)
			plan, err := PreviewFork("a", raw)
			require.Thatf(t, err == nil && plan.ReplyCompleted == tc.complete && plan.NextUserID != "", "completion=%v, next=%q, err=%v", plan.ReplyCompleted, plan.NextUserID, err)
		})
	}
}
