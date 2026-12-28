//go:build unix

package native

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendCodexNativeToolContent(t *testing.T) {
	s, k := scopeForTest(t)
	for _, tc := range []struct {
		name, row, text string
		running, failed bool
	}{
		{"mcp", `{"type":"mcpToolCall","id":"i","server":"local","tool":"example","arguments":{"param":1},"result":{"content":[{"type":"text","text":"returned"}],"_meta":{"opaque":"not-for-display"}},"status":"completed"}`, "returned", false, false},
		{"dynamic", `{"type":"dynamicToolCall","id":"i","tool":"test","arguments":{},"contentItems":[{"type":"inputText","text":"returned"}],"status":"completed"}`, "returned", false, false},
		{"output", `{"type":"functionCallOutput","id":"i","name":"public","output":[{"type":"input_text","text":"returned"},{"type":"encrypted_content","encrypted_content":"not-for-display"}]}`, "returned\n[tool output]", false, false},
		{"mcp result error", `{"type":"mcpToolCall","id":"i","server":"local","tool":"example","arguments":{},"result":{"isError":true,"content":[{"type":"text","text":"declined"}]},"status":"completed"}`, "declined", false, true},
		{"mcp error", `{"type":"mcpToolCall","id":"i","server":"local","tool":"example","arguments":{},"error":{"message":"declined"},"status":"failed"}`, "MCP tool failed", false, true},
		{"running", `{"type":"commandExecution","id":"i","command":"pwd","cwd":"/work","commandActions":[],"status":"inProgress"}`, "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := `{"thread":{"id":"th","cwd":"/work","sessionId":"s","turns":[{"id":"t","status":"inProgress","items":[` + tc.row + `]}]}}`
			h, e := DecodeRead(t.Context(), s, k, "/work", []byte(wire))
			require.NoError(t, e)
			p, e := h.Project(driver.Span{})
			require.That(t, e == nil && len(p.Items) == 1, e)
			v := p.Items[0]
			require.Thatf(t, v.Role == "tool" && v.Text == tc.text && v.Running == tc.running && v.Error == tc.failed && p.History.Records[0].Text == "", "wrong tool projection: %+v", v)
			out, _ := json.Marshal(p)
			require.That(t, !strings.Contains(string(out), "not-for-display"), "returned hidden tool data")
		})
	}
}
