package session

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

// A change to canonical keys would affect stable aliases, refresh and fork
// checkpoints. Compare the optimized encoding to the original two stages.
func TestPreviewCanonicalKeyCompatibility(t *testing.T) {
	t.Parallel()
	legacyKey := func(m message) string {
		var parts []content
		if m.stream != nil {
			parts = m.stream
		} else {
			var text string
			if json.Unmarshal(m.Content, &text) == nil {
				parts = []content{{Type: "text", Text: text}}
			} else {
				_ = json.Unmarshal(m.Content, &parts)
			}
		}
		m.Content, _ = json.Marshal(parts)
		b, _ := json.Marshal(messageJSON(m))
		return fmt.Sprintf("%s:%x", m.Role, sha256.Sum256(b))
	}
	shown, exit := true, 7
	base := message{Role: "custom", CustomType: "x", Details: json.RawMessage(`{"key":"x"}`), Timestamp: json.RawMessage("123"), ToolCallID: "id", ToolName: "tool", IsError: &shown, StopReason: "stop", ErrorMessage: "Error", Command: "cmd", Output: "out", Summary: "summary", ExitCode: &exit, Display: &shown}
	var cases []message
	for _, raw := range []string{"", " \n null", "[]", `"inline \u003c&"`, ` [{"type":"text","text":"a"},{"type":"image","mimeType":"image/png","data":"aBc=="},{"type":"toolCall","arguments":{"op":"<"}}]`, `{"not":"blocks"}`, `[{"type":"text","text":0}]`} {
		m := base
		m.Content = json.RawMessage(raw)
		cases = append(cases, m)
	}
	for _, args := range []string{`{ "a":"&" }`, `{"unfinished":`} {
		m := base
		m.stream = []content{{Type: "toolCall", Arguments: json.RawMessage(args)}}
		cases = append(cases, m)
	}
	for i, m := range cases {
		got, want := keyOf(m), legacyKey(m)
		require.Thatf(t, got == want, "case %d: changed message key", i)
	}
}
