//go:build linux

package daemon_test

import (
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

// A nested error is a diagnostic, not a failed assistant message_end.
// Hold the retry until the diagnostic has actually reached subscribers.
func (p *parityRun) retryAfterUpdateError() {
	p.t.Helper()
	p.emit(`{"type":"message_update","assistantMessageEvent":{"type":"error","error":{"role":"assistant","content":[{"type":"text","text":"Partial reply"}],"stopReason":"error","errorMessage":"temporary"}}}`)
	if p.check("temporary error", parityText("Partial reply")).Meta.QueuePaused {
		p.t.Error("nested error paused the queue before retry")
	}
	p.emit(`{"type":"auto_retry_start"}`, `{"type":"agent_start"}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Retry succeeded"}],"stopReason":"stop"}}`,
		`{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
}

func TestPiRetryQueue(t *testing.T) {
	for i, name := range []string{"direct", "controller"} {
		t.Run(name, func(t *testing.T) {
			p := parityFixture(t, "RetryQueue", i)
			p.hold()
			next, err := p.submit("later", "next", "waiting after retry")
			require.That(t, err == nil && next.State == "queued", err, next)
			p.retryAfterUpdateError()
			s, _ := p.snapshot(p.w)
			require.That(t, !s.Meta.QueuePaused, "successful retry left queue paused", s.Meta.PendingOperations)
			p.awaitOp("later", "completed")
		})
	}
}
