//go:build linux

package daemon_test

import (
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestRouteLiveRetryWire(t *testing.T) {
	for _, tc := range []struct {
		name, before, after string
		count               int
	}{
		{"error", `{"type":"message_update","assistantMessageEvent":{"type":"error","error":{"role":"assistant","content":[{"type":"text","text":"transient"}],"stopReason":"error"}}}`, "", 2},
		{"tool", `{"type":"tool_execution_start","toolCallId":"call","toolName":"read","args":{}}`, `{"type":"message_end","message":{"role":"toolResult","toolCallId":"call","toolName":"read","content":[{"type":"text","text":"done"}]}}`, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := parityFixture(t, "Retry", 1)
			p.hold()
			p.emit(tc.before)
			p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool {
				return len(s.Items) == 2 && (s.Items[1].Text == "transient" || s.Items[1].ToolID == "call" && s.Items[1].Running)
			})
			p.emit(`{"type":"auto_retry_start"}`, `{"type":"agent_start"}`)
			if tc.after != "" {
				p.emit(tc.after)
			}
			p.emit(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"success"}],"stopReason":"stop"}}`, `{"type":"agent_settled"}`)
			p.awaitOp("run", "completed")
			// Wait for the fixture's native user cursor, not just settlement.
			s := p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool {
				return !s.Meta.Busy && len(s.Items) >= tc.count && strings.HasPrefix(s.Items[0].ID, "e")
			})
			require.That(t, len(s.Items) == tc.count && s.Meta.MessageCount == tc.count && s.Items[0].Text == "/controller-hold" && s.Items[tc.count-1].Text == "success", s.Meta.MessageCount, s.Items)
			if tc.after != "" {
				require.That(t, s.Items[1].ToolID == "call" && !s.Items[1].Running, s.Items[1])
			}
		})
	}
}
