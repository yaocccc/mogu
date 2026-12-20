package subsession

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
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

var (
	header = `{"type":"worker_transcript_header","version":1,"id":"` + fixtureID + `","cwd":"/w","entries":[` +
		`{"type":"message","id":"a","parentId":null,"message":{"role":"user","content":[{"type":"text","text":"INHERITED"}],"timestamp":1}}]}`
	start = `{"type":"agent_start"}`
	user  = `{"type":"message_end","message":{"role":"user","content":[{"type":"text","text":"CHILD_PROMPT"}],"timestamp":2}}`
	delta = func(s string) string {
		return `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"` + s + `"}}`
	}
	reply = `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"CHILD_DONE"}],"timestamp":3,"stopReason":"stop"}}`
	end   = `{"type":"worker_transcript_end","status":"completed","complete":true}`
)

func text(r *Replay) string {
	var b strings.Builder
	for _, it := range r.View().Items {
		b.WriteString(it.Role + ":" + it.Text + "|")
	}
	return b.String()
}

func TestReplayLiveAndEnd(t *testing.T) {
	d := Transcript{Version: 1, ID: fixtureID}
	var r Replay
	r.Apply(ReplayRead{Descriptor: d, Batch: Batch{Reset: true, Records: records(header, start, user, delta("CHILD_"), delta("PART"))}})
	got := text(&r)
	require.Thatf(t, !strings.Contains(got, "INHERITED") && strings.Contains(got, "user:CHILD_PROMPT") && strings.Contains(got, "CHILD_PART"), "live view: %s", got)
	require.That(t, r.Busy() && !r.Stopped, "live recording not busy")
	r.Apply(ReplayRead{Descriptor: d, Batch: Batch{Records: records(reply, `{"type":"agent_end"}`, end)}})
	got = text(&r)
	require.Thatf(t, strings.Contains(got, "assistant:CHILD_DONE") && !r.Busy() && r.Stopped && r.Status == "completed" && !r.Incomplete, "ended: %s %+v", got, r)
}

func TestReplayIncompleteAndInvalid(t *testing.T) {
	d := Transcript{Version: 1, ID: fixtureID}
	var r Replay
	r.Apply(ReplayRead{Descriptor: d, Batch: Batch{Reset: true, Records: records(header, start, user, `{"type":"worker_transcript_end","status":"failed","complete":false,"error":"CRASH"}`)}})
	require.Thatf(t, r.Stopped && r.Incomplete && r.Detail == "CRASH" && r.Status == "failed", "incomplete end: %+v", r)

	// A replacement without a header keeps the readable recording.
	var k Replay
	k.Apply(ReplayRead{Descriptor: d, Batch: Batch{Reset: true, Records: records(header, start, user)}})
	k.Apply(ReplayRead{Descriptor: d, Batch: Batch{Reset: true, Records: records(user)}})
	if !strings.Contains(text(&k), "CHILD_PROMPT") || !k.Incomplete || !errors.Is(k.Err, ErrInvalid) || k.Busy() {
		t.Fatalf("bad replacement: %s %+v", text(&k), k)
	}

	// A task that ended without a terminal record stops as incomplete.
	var e Replay
	e.Apply(ReplayRead{Descriptor: d, Batch: Batch{Reset: true, Records: records(header, start, user)}})
	e.Apply(ReplayRead{Descriptor: d, TaskEnded: true})
	require.Thatf(t, e.Stopped && e.Incomplete && !e.Busy(), "task ended: %+v", e)
}

func TestReplayRetriesTransientReadFromLastGoodBatch(t *testing.T) {
	for _, err := range []error{context.DeadlineExceeded, &rpc.ExtensionError{Code: "transcript-read-failed", Message: "temporary"}} {
		var r Replay
		r.Apply(ReplayRead{Batch: Batch{Reset: true, Records: records(header, start, user)}})
		before := text(&r)
		r.Apply(ReplayRead{Err: err})
		require.That(t, !r.Stopped && r.Incomplete && errors.Is(r.Err, err) && text(&r) == before, "temporary read error ended the recording")
		r.Apply(ReplayRead{Batch: Batch{Records: records(reply, end)}})
		require.That(t, r.Stopped && !r.Incomplete && r.Err == nil && r.Status == "completed")
		require.That(t, strings.Contains(text(&r), "CHILD_DONE") && strings.Count(text(&r), "CHILD_PROMPT") == 1)
	}
}

func TestEventBatchCoalescesDeltas(t *testing.T) {
	out := eventBatch(records(start, delta("a"), delta("b"), delta("c"), user, delta("d")))
	require.Thatf(t, len(out) == 4 && strings.Contains(string(out[1]), `"delta":"abc"`) && string(out[3]) == delta("d"), "%s", out)
}

type fakeClient struct {
	raw json.RawMessage
	err error
	got any
}

func (f *fakeClient) CallExtension(_ context.Context, method string, params any) (json.RawMessage, error) {
	if method != "audit.transcript" {
		return nil, errors.New("unexpected method " + method)
	}
	f.got = params
	return f.raw, f.err
}

func TestCursorReadValidatesAndClassifies(t *testing.T) {
	d := Transcript{Version: 1, ID: fixtureID}
	c := &fakeClient{raw: json.RawMessage(`{"cursor":"` + fixtureID + `","reset":true,"records":[` + header + `],"more":true,"partial":true}`)}
	next, batch, err := Cursor{}.Read(t.Context(), c, "audit.transcript", d)
	require.Thatf(t, err == nil && batch.Reset && batch.More && len(batch.Records) == 1 && next.Partial(), "read: %+v %v", batch, err)
	b, _ := json.Marshal(c.got)
	require.Thatf(t, !strings.Contains(string(b), "/"), "request carries a path: %s", b)
	for _, raw := range []string{`{"cursor":"x","records":[]}`, `{"cursor":"` + fixtureID + `","records":[{"no":"type"}]}`, `[]`} {
		c.raw = json.RawMessage(raw)
		if _, _, err := (Cursor{}).Read(t.Context(), c, "audit.transcript", d); Reason(err) != ReasonInvalid {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	_, _, err = (Cursor{}).Read(t.Context(), c, "audit.transcript", Transcript{Version: 1, ID: "../x"})
	require.That(t, Reason(err) == ReasonInvalid, err)
	for code, want := range map[string]string{"transcript-not-found": ReasonMissing, "transcript-permission": ReasonDenied, "invalid-transcript": ReasonInvalid, "unavailable": ReasonUnsupported, "transcript-read-failed": ReasonFailed} {
		c.raw, c.err = nil, &rpc.ExtensionError{Code: code, Message: code}
		if _, _, err := (Cursor{}).Read(t.Context(), c, "audit.transcript", d); Reason(err) != want {
			t.Fatalf("%s: %s", code, Reason(err))
		}
	}
	require.That(t, Reason(rpc.ErrExtensionUnavailable) == ReasonUnsupported && Reason(context.DeadlineExceeded) == ReasonFailed, "bridge errors")
}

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
