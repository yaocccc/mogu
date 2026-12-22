package daemon

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

const replayFixtureID = "00000000-0000-4000-8000-0000000000aa"

func rawRecords(lines ...string) []json.RawMessage {
	out := make([]json.RawMessage, len(lines))
	for i, l := range lines {
		out[i] = json.RawMessage(l)
	}
	return out
}

type textRecording string

func (s textRecording) ReplayRecording(records []json.RawMessage, reset bool) (driver.RecordingProjection, error) {
	if reset {
		s = ""
	}
	for _, record := range records {
		var row struct{ Body string }
		if json.Unmarshal(record, &row) != nil || row.Body == "" {
			return driver.RecordingProjection{}, errInvalidTranscript
		}
		s += textRecording(row.Body)
	}
	return driver.RecordingProjection{Next: s, Busy: true, Items: []view.Item{{Text: string(s)}}}, nil
}

func TestReplayPolicy(t *testing.T) {
	first := driver.RecordingPage{Records: rawRecords(`{"type":"row","body":"a"}`)}
	second := driver.RecordingPage{Records: rawRecords(`{"type":"row","body":"b"}`)}
	var unsupported childReplayState
	unsupported.apply(childReplayRead{page: first})
	require.That(t, unsupported.stopped && transcriptReason(unsupported.err) == proto.WorkerTranscriptUnsupported)

	r := newChildReplay(textRecording(""))
	r.apply(childReplayRead{page: first})
	branch := r
	branch.apply(childReplayRead{err: context.Canceled})
	require.That(t, branch.busy() && branch.incomplete && transcriptReason(branch.err) == proto.WorkerTranscriptFailed)
	branch.apply(childReplayRead{page: second})
	require.That(t, branch.err == nil && !branch.incomplete && branch.view().Items[0].Text == "ab")
	r.apply(childReplayRead{page: driver.RecordingPage{Reset: true}, partial: true})
	require.That(t, r.busy() && r.view().Items[0].Text == "a")
	r.apply(childReplayRead{page: second, taskEnded: true})
	require.That(t, r.stopped && !r.busy() && r.incomplete && r.view().Items[0].Text == "b")
	require.That(t, branch.busy() && branch.view().Items[0].Text == "ab")
}

type recordingReaderFunc func(context.Context, driver.RecordingRequest) (driver.RecordingPage, error)

func (read recordingReaderFunc) ReadRecording(ctx context.Context, req driver.RecordingRequest) (driver.RecordingPage, error) {
	return read(ctx, req)
}

func TestRecordingGrantedCursor(t *testing.T) {
	const start = `{"type":"start"}`
	ctx := t.Context()
	d := childTranscript{Version: 1, ID: replayFixtureID, Incomplete: true, Error: "incomplete"}
	calls, checks := 0, 0
	before := func(context.Context) error { checks++; return nil }
	page := driver.RecordingPage{Cursor: "00000000-0000-4000-8000-0000000000bb", Reset: true, More: true, Partial: true, Records: rawRecords(start)}
	var wantCursor string
	r := recordingReaderFunc(func(ctx context.Context, req driver.RecordingRequest) (driver.RecordingPage, error) {
		calls++
		require.That(t, req.Method == "audit.transcript" && req.ID == d.ID && req.Version == d.Version && req.Incomplete && req.Error == d.Error)
		require.That(t, req.Cursor == wantCursor && req.BeforeRead != nil)
		return page, req.BeforeRead(ctx)
	})
	var first childCursor
	_, _, err := first.readGranted(ctx, r, "audit.transcript", childTranscript{Version: 1, ID: "../x"}, before)
	require.That(t, transcriptReason(err) == proto.WorkerTranscriptInvalid && calls == 0)
	_, _, err = first.readGranted(ctx, r, "audit.transcript", d, nil)
	require.That(t, err != nil && calls == 0)
	next, batch, err := first.readGranted(ctx, r, "audit.transcript", d, before)
	require.NoError(t, err)
	require.That(t, calls == 1 && checks == 1 && next.partial && batch.More && batch.Reset && len(batch.Records) == 1 && string(batch.Records[0]) == start)
	wantCursor = page.Cursor
	for _, bad := range []driver.RecordingPage{{Cursor: "../x"}, {Cursor: replayFixtureID, Records: rawRecords(`{"no":"type"}`)}} {
		page = bad
		kept, batch, err := next.readGranted(ctx, r, "audit.transcript", d, before)
		require.That(t, transcriptReason(err) == proto.WorkerTranscriptInvalid && kept == next && len(batch.Records) == 0)
	}
	require.That(t, calls == 3 && checks == 3)
	page = driver.RecordingPage{Cursor: replayFixtureID, Records: rawRecords(start)}
	for _, stop := range []error{context.Canceled, context.DeadlineExceeded} {
		kept, batch, err := next.readGranted(ctx, r, "audit.transcript", d, func(context.Context) error { return stop })
		require.That(t, err == stop && transcriptReason(err) == proto.WorkerTranscriptFailed && kept == next && len(batch.Records) == 0)
	}
}

func TestRecordingTask(t *testing.T) {
	task := recordingTask(7, "p/m", true, json.RawMessage(`{"version":1,"id":"`+replayFixtureID+`","method":"payload.transcript","path":"../x"}`))
	require.That(t, task.index == 7 && task.modelID == "p/m" && task.active && task.transcript != nil && *task.transcript == (childTranscript{Version: 1, ID: replayFixtureID}))
	for _, raw := range []string{"", "null"} {
		task := recordingTask(0, "", false, json.RawMessage(raw))
		require.That(t, task.transcript == nil && !task.malformed)
	}
	for _, raw := range []string{`{"version":1,"id":"../../x"}`, `{"version":2,"id":"` + replayFixtureID + `"}`, `"bad"`} {
		task := recordingTask(0, "", false, json.RawMessage(raw))
		require.That(t, task.transcript == nil && task.malformed)
	}
}
