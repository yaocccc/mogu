package session

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

// Use a fixed iteration count (-benchtime=100x) to keep the growing reply
// comparable across history sizes.
func BenchmarkApplyTailDelta(b *testing.B) {
	const user = `{"role":"user","timestamp":%d,"content":[{"type":"text","text":"short input"}]}`
	for _, tc := range []struct {
		name    string
		n       int
		message string
	}{
		{"0", 0, user},
		{"1000", 1000, user},
		{"10000", 10000, user},
		{"two-blocks", 1000, `{"role":"assistant","timestamp":%d,"content":[{"type":"thinking","thinking":"why"},{"type":"text","text":"answer"}]}`},
	} {
		b.Run(tc.name, func(b *testing.B) {
			messages := make([]string, tc.n)
			for i := range messages {
				messages[i] = fmt.Sprintf(tc.message, i+1)
			}
			var s State
			require.NoError(b, s.LoadMessages([]byte(`{"messages":[`+strings.Join(messages, ",")+`]}`)))
			n := len(s.Items)
			delta := json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"a"}}`)
			s.Apply(delta)
			b.ReportAllocs()
			for b.Loop() {
				s.Apply(delta)
			}
			require.That(b, len(s.Items) == n+1 && len(s.Items[n].Text) == b.N+1, "missing history or tail delta")
		})
	}
}

// Start with an existing reply and grow it across independent event batches.
// Use a fixed iteration count so both versions append the same number of bytes.
func BenchmarkStreamAppend(b *testing.B) {
	for _, kind := range []string{"text_delta", "thinking_delta", "toolcall_delta"} {
		b.Run(kind, func(b *testing.B) {
			var s State
			event := func(delta string) json.RawMessage {
				return json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"` + kind + `","contentIndex":0,"delta":"` + delta + `"}}`)
			}
			const n = 256 << 10
			s.Apply(event(strings.Repeat("x", n)))
			batch := []json.RawMessage{event("ab"), event("cd")}
			b.ReportAllocs()
			for b.Loop() {
				s.ApplyBatch(batch)
			}
			c := s.live[0].msg.stream[0]
			require.That(b, len(c.Text)+len(c.Thinking)+len(c.Data) == n+4*b.N, "lost streamed data")
		})
	}
}
