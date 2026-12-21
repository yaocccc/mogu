package pi

import (
	"encoding/json"
	"errors"
	"io"
	"testing"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiDialogTitles(t *testing.T) {
	for _, tc := range []struct {
		native, title string
		internal      bool
	}{
		{"pi-goui:ask-question:v1", "mogu:ask-question:v1", false},
		{"pi-goui:settings:v1", "pi-goui:settings:v1", true},
		{"Name", "Name", false},
	} {
		var run runEvents
		ev, ok := run.translate([]byte(`{"type":"extension_ui_request","method":"input","id":"native","title":"` + tc.native + `"}`))
		require.That(t, ok && ev.Dialog != nil, tc.native)
		var display struct{ Title string }
		require.NoError(t, json.Unmarshal(ev.Dialog.Display, &display))
		require.That(t, ev.Dialog.Title == tc.title && display.Title == tc.title && ev.Dialog.Internal == tc.internal, ev.Dialog)
	}
}

func TestPiSettleAfterAgentEnd(t *testing.T) {
	var run runEvents
	run.translate([]byte(`{"type":"agent_start"}`))
	run.translate([]byte(`{"type":"message_end","message":{"role":"assistant","stopReason":"aborted"}}`))
	// Post-processing and queued input may still be active at agent_end.
	ev, emitted := run.translate([]byte(`{"type":"agent_end"}`))
	require.That(t, !emitted || ev.Kind != driver.TurnEnded, "agent_end consumed the unkeyed turn before agent_settled")
	ev, emitted = run.translate([]byte(`{"type":"agent_settled"}`))
	require.That(t, emitted && ev.Kind == driver.TurnEnded && ev.TurnID == "" && ev.Text == "turn_failed" && ev.Outcome == driver.TurnInterrupted, "settled lost the aborted turn", ev)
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
			ev, _ := run.translate([]byte(msg))
			require.That(t, ev.Kind != driver.TurnEnded, "premature end", ev)
		}
		ev, ok := run.translate([]byte(`{"type":"agent_settled"}`))
		require.Thatf(t, ok && ev.Outcome == tc.want && (ev.Text != "") == (tc.want == driver.TurnFailed), "got %+v, want outcome %q", ev, tc.want)
	}
}

func TestPiTerminalEvidenceIndependentOfDisplay(t *testing.T) {
	const failed = `{"type":"message_end","message":{"role":"assistant","stopReason":"error"}}`
	const completed = `{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":"done"}}`
	const badDisplay = `"assistantMessageEvent":{"contentIndex":"invalid"}`
	for _, tc := range []struct {
		name   string
		frames []string
		want   driver.TurnOutcome
	}{
		{"error", []string{`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"private"},` + badDisplay + `}`}, driver.TurnFailed},
		{"aborted", []string{`{"type":"message_end","message":{"role":"assistant","stopReason":"aborted"},` + badDisplay + `}`}, driver.TurnInterrupted},
		{"no retry", []string{failed, completed}, driver.TurnFailed},
		{"invalid diagnostic", []string{`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":{"message":"private"}}}`}, driver.TurnFailed},
		{"child", []string{completed, `{"type":"message_end","message":{"parentToolCallId":"p","role":"assistant","stopReason":"error"},` + badDisplay + `}`}, driver.TurnCompleted},
		{"nested update", []string{`{"type":"message_update","assistantMessageEvent":{"type":"error","error":{"role":"assistant","stopReason":"error"}}}`, completed}, driver.TurnCompleted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var run runEvents
			run.translate([]byte(`{"type":"agent_start"}`))
			for _, frame := range tc.frames {
				ev, _ := run.translate([]byte(frame))
				require.That(t, ev.Kind != driver.TurnEnded && ev.Text != "private", ev)
			}
			ev, ok := run.translate([]byte(`{"type":"agent_settled"}`))
			failed := tc.want != driver.TurnCompleted
			require.That(t, ok && ev.Kind == driver.TurnEnded && ev.Outcome == tc.want &&
				ev.State != nil && ev.State.Failed == failed && (ev.Text == "turn_failed") == failed, ev)
		})
	}
}

func TestPiAssistantText(t *testing.T) {
	msg := []byte(`{"message":{"role":"assistant","content":[{"type":"thinking","text":"secret"},{"type":"toolCall","text":"args"},{"type":"text","text":"answer"}]}}`)
	got := AssistantText(msg)
	require.That(t, got == "answer", got)
	require.That(t, AssistantText([]byte(`{"message":{"role":"toolResult","content":"secret"}}`)) == "", "tool output emitted")
	for _, child := range []string{
		`{"parentToolCallId":"p","message":{"role":"assistant","content":"child"}}`,
		`{"message":{"role":"assistant","parentToolCallId":"p","content":"child"}}`,
	} {
		require.That(t, AssistantText([]byte(child)) == "", "child output emitted")
	}
}

func TestLargeFrameIsNotTerminalEvidence(t *testing.T) {
	var run runEvents
	run.translate([]byte(`{"type":"agent_start"}`))
	for _, loss := range []error{rpc.ErrFrameTooLarge, rpc.ErrInvalidFrame} {
		e, ok, err := run.translateFrame(rpc.Event{Err: loss})
		require.Thatf(t, err == nil && ok && e.Kind == driver.TurnDiagnostic && e.Text == loss.Error() && e.Dialog == nil && run.active, "lost frame: %+v %v", e, err)
	}
	e, ok, err := run.translateFrame(rpc.Event{Data: []byte(`{"type":"agent_settled","aborted":true}`)})
	require.Thatf(t, err == nil && ok && e.Kind == driver.TurnEnded && e.Outcome == driver.TurnInterrupted, "subsequent settlement: %+v %v", e, err)
	_, _, err = run.translateFrame(rpc.Event{Err: io.ErrUnexpectedEOF})
	require.Thatf(t, errors.Is(err, io.ErrUnexpectedEOF), "stream error swallowed: %v", err)
}
