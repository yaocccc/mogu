package session

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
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
			if err := s.LoadMessages([]byte(`{"messages":[` + strings.Join(messages, ",") + `]}`)); err != nil {
				b.Fatal(err)
			}
			n := len(s.Items)
			delta := json.RawMessage(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"a"}}`)
			s.Apply(delta)
			b.ReportAllocs()
			for b.Loop() {
				s.Apply(delta)
			}
			if len(s.Items) != n+1 || len(s.Items[n].Text) != b.N+1 {
				b.Fatal("missing history or tail delta")
			}
		})
	}
}
