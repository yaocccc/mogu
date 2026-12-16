package pi

import (
	"errors"
	"io"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
)

func TestLargeFrameIsNotTerminalEvidence(t *testing.T) {
	var run runEvents
	run.translate([]byte(`{"type":"agent_start"}`))
	for _, loss := range []error{rpc.ErrFrameTooLarge, rpc.ErrInvalidFrame} {
		e, ok, err := run.translateFrame(rpc.Event{Err: loss})
		if err != nil || !ok || e.Kind != driver.TurnDiagnostic || e.Text != loss.Error() || e.Dialog != nil || !run.active {
			t.Fatalf("lost frame: %+v %v", e, err)
		}
	}
	e, ok, err := run.translateFrame(rpc.Event{Data: []byte(`{"type":"agent_settled","aborted":true}`)})
	if err != nil || !ok || e.Kind != driver.TurnEnded || e.Outcome != driver.TurnInterrupted {
		t.Fatalf("subsequent settlement: %+v %v", e, err)
	}
	if _, _, err := run.translateFrame(rpc.Event{Err: io.ErrUnexpectedEOF}); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("stream error swallowed: %v", err)
	}
}
