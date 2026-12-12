package pi

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func TestPiSettleAfterAgentEnd(t *testing.T) {
	var run runEvents
	run.translate([]byte(`{"type":"agent_start"}`))
	run.translate([]byte(`{"type":"message_end","message":{"role":"assistant","stopReason":"aborted"}}`))
	// Post-processing and queued input may still be active at agent_end.
	if ev, emitted := run.translate([]byte(`{"type":"agent_end"}`)); emitted && ev.Kind == driver.TurnEnded {
		t.Fatal("agent_end consumed the unkeyed turn before agent_settled")
	}
	if ev, emitted := run.translate([]byte(`{"type":"agent_settled"}`)); !emitted || ev.Kind != driver.TurnEnded || ev.TurnID != "" || ev.Text != "turn_failed" || ev.Outcome != driver.TurnInterrupted {
		t.Fatal("settled lost the aborted turn", ev)
	}
}

func TestPiSettledEvidence(t *testing.T) {
	var run runEvents
	for _, tc := range []struct {
		messages []string
		want     driver.TurnOutcome
	}{
		{nil, driver.NoTurnEvidence},
		{[]string{`{"type":"message_end","message":{"role":"assistant","stopReason":"toolUse"}}`}, driver.NoTurnEvidence},
		{[]string{`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"secret"}}`}, driver.TurnFailed},
		{[]string{
			`{"type":"message_end","message":{"role":"assistant","stopReason":"error"}}`,
			`{"type":"auto_retry_start"}`,
			`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":"answer"}}`,
		}, driver.TurnCompleted},
	} {
		run.translate([]byte(`{"type":"agent_start"}`))
		for _, msg := range tc.messages {
			if ev, _ := run.translate([]byte(msg)); ev.Kind == driver.TurnEnded {
				t.Fatal("premature end", ev)
			}
		}
		ev, ok := run.translate([]byte(`{"type":"agent_settled"}`))
		if !ok || ev.Outcome != tc.want || (ev.Text != "") != (tc.want == driver.TurnFailed) {
			t.Fatalf("got %+v, want outcome %q", ev, tc.want)
		}
	}
}

func TestPiAssistantText(t *testing.T) {
	msg := []byte(`{"message":{"role":"assistant","content":[{"type":"thinking","text":"secret"},{"type":"toolCall","text":"args"},{"type":"text","text":"answer"}]}}`)
	if got := AssistantText(msg); got != "answer" {
		t.Fatal(got)
	}
	if AssistantText([]byte(`{"message":{"role":"toolResult","content":"secret"}}`)) != "" {
		t.Fatal("tool output emitted")
	}
}
