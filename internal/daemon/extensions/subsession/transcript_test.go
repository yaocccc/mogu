package subsession

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

const fixtureID = "00000000-0000-4000-8000-0000000000aa"

func records(lines ...string) []json.RawMessage {
	out := make([]json.RawMessage, len(lines))
	for i, l := range lines {
		out[i] = json.RawMessage(l)
	}
	return out
}

const start = `{"type":"start"}`

type recordingFunc func(context.Context, driver.RecordingRequest) (driver.RecordingPage, error)

func (read recordingFunc) ReadRecording(ctx context.Context, req driver.RecordingRequest) (driver.RecordingPage, error) {
	return read(ctx, req)
}

func TestRecordingGrantedCursor(t *testing.T) {
	type granted interface {
		ReadGranted(context.Context, driver.RecordingReader, string, Transcript, func(context.Context) error) (Cursor, Batch, error)
	}
	first, ok := any(Cursor{}).(granted)
	require.That(t, ok, "no typed recording cursor")
	ctx := t.Context()
	d := Transcript{Version: 1, ID: fixtureID, Incomplete: true, Error: "incomplete"}
	calls, checks := 0, 0
	before := func(context.Context) error { checks++; return nil }
	page := driver.RecordingPage{Cursor: "00000000-0000-4000-8000-0000000000bb", Reset: true, More: true, Partial: true, Records: records(start)}
	var wantCursor string
	r := recordingFunc(func(ctx context.Context, req driver.RecordingRequest) (driver.RecordingPage, error) {
		calls++
		require.That(t, req.Method == "audit.transcript" && req.ID == d.ID && req.Version == d.Version && req.Incomplete && req.Error == d.Error)
		require.That(t, req.Cursor == wantCursor && req.BeforeRead != nil)
		return page, req.BeforeRead(ctx)
	})
	_, _, err := first.ReadGranted(ctx, r, "audit.transcript", Transcript{Version: 1, ID: "../x"}, before)
	require.That(t, Reason(err) == ReasonInvalid && calls == 0)
	_, _, err = first.ReadGranted(ctx, r, "audit.transcript", d, nil)
	require.That(t, err != nil && calls == 0)
	next, batch, err := first.ReadGranted(ctx, r, "audit.transcript", d, before)
	require.NoError(t, err)
	require.That(t, calls == 1 && checks == 1 && next.Partial() && batch.More && batch.Reset && len(batch.Records) == 1 && string(batch.Records[0]) == start)
	wantCursor = page.Cursor
	for _, bad := range []driver.RecordingPage{{Cursor: "../x"}, {Cursor: fixtureID, Records: records(`{"no":"type"}`)}} {
		page = bad
		kept, batch, err := any(next).(granted).ReadGranted(ctx, r, "audit.transcript", d, before)
		require.That(t, Reason(err) == ReasonInvalid && kept == next && len(batch.Records) == 0)
	}
	require.That(t, calls == 3 && checks == 3)
	page = driver.RecordingPage{Cursor: fixtureID, Records: records(start)}
	for _, stop := range []error{context.Canceled, context.DeadlineExceeded} {
		kept, batch, err := next.ReadGranted(ctx, r, "audit.transcript", d, func(context.Context) error { return stop })
		require.That(t, err == stop && Reason(err) == ReasonFailed && kept == next && len(batch.Records) == 0)
	}
}

func TestRecordingTask(t *testing.T) {
	task := RecordingTask(7, "p/m", true, json.RawMessage(`{"version":1,"id":"`+fixtureID+`","method":"payload.transcript","path":"../x"}`))
	require.That(t, task.Index == 7 && task.ModelID == "p/m" && task.Active && task.Transcript != nil && *task.Transcript == (Transcript{Version: 1, ID: fixtureID}))
	for _, raw := range []string{"", "null"} {
		task := RecordingTask(0, "", false, json.RawMessage(raw))
		require.That(t, task.Transcript == nil && !task.Malformed)
	}
	for _, raw := range []string{`{"version":1,"id":"../../x"}`, `{"version":2,"id":"` + fixtureID + `"}`, `"bad"`} {
		task := RecordingTask(0, "", false, json.RawMessage(raw))
		require.That(t, task.Transcript == nil && task.Malformed)
	}
}
