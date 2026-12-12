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
	if ev, emitted := run.translate([]byte(`{"type":"agent_settled"}`)); !emitted || ev.Kind != driver.TurnEnded || ev.TurnID != "" || ev.Text != "turn_failed" {
		t.Fatal("settled lost the aborted turn", ev)
	}
}
