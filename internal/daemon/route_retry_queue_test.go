//go:build linux

package daemon_test

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

// A nested error is a diagnostic, not a failed assistant message_end.
// Hold the retry until the diagnostic has actually reached subscribers.
func (p *piScenarioRun) retryAfterUpdateError() {
	p.t.Helper()
	p.emit(`{"type":"message_update","assistantMessageEvent":{"type":"error","error":{"role":"assistant","content":[{"type":"text","text":"Partial reply"}],"stopReason":"error","errorMessage":"temporary"}}}`)
	s := p.check("temporary error", piScenarioText("Partial reply"))
	require.That(p.t, s.Meta.Busy && p.op("run").State == "accepted", "nested diagnostic ended the turn")
	require.That(p.t, !strings.Contains(stringify(s.Items), "temporary"), "private diagnostic exposed")
}

func (p *piScenarioRun) retryAfterFailedEnd() {
	p.t.Helper()
	p.emit(`{"type":"message_end","message":{"role":"assistant","content":"Partial reply","stopReason":"error","errorMessage":{"details":"private"}}}`)
	s := p.check("temporarily failed", piScenarioText("Partial reply"))
	require.That(p.t, s.Meta.Busy && p.op("run").State == "accepted" && s.Items[len(s.Items)-1].Error,
		"failed message must remain visible without settling the turn")
}

func (p *piScenarioRun) retrySucceeds() {
	p.t.Helper()
	p.emit(`{"type":"auto_retry_start"}`, `{"type":"agent_start"}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Retry succeeded"}],"stopReason":"stop"}}`,
		`{"type":"agent_settled"}`)
	p.awaitOp("run", "completed")
}

func TestPiRetryPreservesDirectDelivery(t *testing.T) {
	for i, path := range []string{"first", "secondary"} {
		for _, tc := range []struct {
			name string
			emit func(*piScenarioRun)
		}{
			{"update", (*piScenarioRun).retryAfterUpdateError},
			{"failed-end", (*piScenarioRun).retryAfterFailedEnd},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				p := piScenarioFixture(t, "Retry", i)
				p.hold()
				in := localInput(p.view.Meta, p.pi, "adjust", "before retry")
				op := p.local(in)
				require.That(t, op.State == "completed", op)
				tc.emit(p)
				require.That(t, p.op(in.OperationID) == op, "diagnostic changed prior receipt")
				p.retrySucceeds()
				s, _ := p.snapshot(p.w)
				require.That(t, !s.Meta.Busy && len(s.Meta.PendingOperations) == 0, s.Meta)
				require.That(t, p.local(in) == op, "retry changed prior receipt")
				p.submitCompleted(t, p.h, p.pi, "later", "after retry")
				p.requirePiDelivery(t, []string{"/controller-hold", in.Text, "after retry"}, 1)
			})
		}
	}
}
