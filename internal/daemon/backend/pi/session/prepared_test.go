package session

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

const preparedHistory = `{"entries":[{"type":"message","id":"u","parentId":null,"message":{"role":"user","content":"question"}},{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":[{"type":"text","text":"answer"}],"stopReason":"stop"}}],"leafId":"a"}`

func TestNativeActivityIdle(t *testing.T) {
	t.Parallel()
	const base = `{"isStreaming":false,"isCompacting":false,"pendingMessageCount":0`
	for _, tc := range []struct {
		fields string
		idle   bool
	}{
		{"", true},
		{`,"steering":[],"followUp":[ ]`, true},
		{`,"steering":["private"]`, false},
		{`,"followUp":["private"]`, false},
		{`,"steering":["private"],"Steering":[]`, false},
		{`,"followUp":null`, false},
		{`,"pendingMessageCount":0`, false},
	} {
		var a NativeActivity
		err := json.Unmarshal(json.RawMessage(base+tc.fields+"}"), &a)
		idle := err == nil && a.Idle()
		require.That(t, idle == tc.idle, tc.fields, err)
	}
}
