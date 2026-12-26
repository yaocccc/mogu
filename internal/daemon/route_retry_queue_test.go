//go:build linux

package daemon_test

import (
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

// A nested error is a diagnostic, not a failed assistant message_end.
// Hold the retry until the diagnostic has actually reached subscribers.
func (p *piScenarioRun) retryAfterUpdateError() {
	p.t.Helper()
	p.emit(`{"type":"message_update","assistantMessageEvent":{"type":"error","error":{"role":"assistant","content":[{"type":"text","text":"Partial reply"}],"stopReason":"error","errorMessage":"temporary"}}}`)
	if p.check("temporary error", piScenarioText("Partial reply")).Meta.QueuePaused {
		p.t.Error("nested error paused the queue before retry")
	}
}

func (p *piScenarioRun) retryAfterFailedEnd() {
	p.t.Helper()
	p.emit(`{"type":"message_end","message":{"role":"assistant","content":"Partial reply","stopReason":"error","errorMessage":{"details":"private"}}}`)
	if !p.check("temporarily failed", piScenarioText("Partial reply")).Meta.QueuePaused {
		p.t.Error("failed run did not pause the queue before retry")
	}
}

func (p *piScenarioRun) retrySucceeds() {
	p.t.Helper()
	p.emit(`{"type":"auto_retry_start"}`, `{"type":"agent_start"}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Retry succeeded"}],"stopReason":"stop"}}`,
		`{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
}

func TestPiRetryQueue(t *testing.T) {
	t.Parallel()
	for i, path := range []string{"first", "secondary"} {
		for _, tc := range []struct {
			name string
			emit func(*piScenarioRun)
		}{
			{"update", (*piScenarioRun).retryAfterUpdateError},
			{"failed-end", (*piScenarioRun).retryAfterFailedEnd},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				p := piScenarioFixture(t, "RetryQueue", i)
				p.hold()
				next, err := p.submit("later", "next", "waiting after retry")
				require.That(t, err == nil && next.State == "queued", err, next)
				tc.emit(p)
				p.retrySucceeds()
				s, _ := p.snapshot(p.w)
				require.That(t, !s.Meta.QueuePaused, "successful retry left queue paused", s.Meta.PendingOperations)
				p.awaitOp("later", "completed")
				_, prompts := p.piCalls(t)
				require.That(t, slices.Equal(prompts, []string{"/controller-hold", "waiting after retry"}), prompts)
			})
		}
	}
}
