package subsession

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// A different recording format, with no native history or session events.
type textRecording string

func (s textRecording) ReplayRecording(records []json.RawMessage, reset bool) (driver.RecordingProjection, error) {
	if reset {
		s = ""
	}
	for _, record := range records {
		var row struct{ Body string }
		if json.Unmarshal(record, &row) != nil || row.Body == "" {
			return driver.RecordingProjection{}, ErrInvalid
		}
		s += textRecording(row.Body)
	}
	return driver.RecordingProjection{Next: s, Busy: true, Items: []view.Item{{Text: string(s)}}}, nil
}

func TestReplayPolicy(t *testing.T) {
	first := Batch{Records: records(`{"type":"row","body":"a"}`)}
	second := Batch{Records: records(`{"type":"row","body":"b"}`)}
	var unsupported Replay
	unsupported.Apply(ReplayRead{Batch: first})
	require.That(t, unsupported.Stopped && Reason(unsupported.Err) == ReasonUnsupported)

	r := NewReplay(textRecording(""))
	r.Apply(ReplayRead{Batch: first})
	branch := r
	branch.Apply(ReplayRead{Err: context.Canceled})
	require.That(t, branch.Busy() && branch.Incomplete && Reason(branch.Err) == ReasonFailed)
	branch.Apply(ReplayRead{Batch: second})
	require.That(t, branch.Err == nil && !branch.Incomplete && branch.View().Items[0].Text == "ab")
	r.Apply(ReplayRead{Batch: Batch{Reset: true}, Partial: true})
	require.That(t, r.Busy() && r.View().Items[0].Text == "a")
	r.Apply(ReplayRead{Batch: second, TaskEnded: true})
	require.That(t, r.Stopped && !r.Busy() && r.Incomplete && r.View().Items[0].Text == "b")
	require.That(t, branch.Busy() && branch.View().Items[0].Text == "ab")
}
