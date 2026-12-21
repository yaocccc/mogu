package child

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/extensions/subsession"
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

func text(r *subsession.Replay) string {
	var b strings.Builder
	for _, it := range r.View().Items {
		b.WriteString(it.Role + ":" + it.Text + "|")
	}
	return b.String()
}

func TestReplayLiveAndEnd(t *testing.T) {
	d := subsession.Transcript{Version: 1, ID: fixtureID}
	r := subsession.NewReplay(&Replay{})
	r.Apply(subsession.ReplayRead{Descriptor: d, Batch: subsession.Batch{Reset: true, Records: records(header, start, user, delta("CHILD_"), delta("PART"))}})
	got := text(&r)
	require.Thatf(t, !strings.Contains(got, "INHERITED") && strings.Contains(got, "user:CHILD_PROMPT") && strings.Contains(got, "CHILD_PART"), "live view: %s", got)
	require.That(t, r.Busy() && !r.Stopped, "live recording not busy")
	r.Apply(subsession.ReplayRead{Descriptor: d, Batch: subsession.Batch{Records: records(reply, `{"type":"agent_end"}`, end)}})
	got = text(&r)
	require.Thatf(t, strings.Contains(got, "assistant:CHILD_DONE") && !r.Busy() && r.Stopped && r.Status == "completed" && !r.Incomplete, "ended: %s %+v", got, r)
}

func TestReplayIncompleteAndInvalid(t *testing.T) {
	d := subsession.Transcript{Version: 1, ID: fixtureID}
	r := subsession.NewReplay(&Replay{})
	r.Apply(subsession.ReplayRead{Descriptor: d, Batch: subsession.Batch{Reset: true, Records: records(header, start, user, `{"type":"worker_transcript_end","status":"failed","complete":false,"error":"CRASH"}`)}})
	require.Thatf(t, r.Stopped && r.Incomplete && r.Detail == "CRASH" && r.Status == "failed", "incomplete end: %+v", r)

	// A replacement without a header keeps the readable recording.
	k := subsession.NewReplay(&Replay{})
	k.Apply(subsession.ReplayRead{Descriptor: d, Batch: subsession.Batch{Reset: true, Records: records(header, start, user)}})
	k.Apply(subsession.ReplayRead{Descriptor: d, Batch: subsession.Batch{Reset: true, Records: records(user)}})
	if !strings.Contains(text(&k), "CHILD_PROMPT") || !k.Incomplete || !errors.Is(k.Err, subsession.ErrInvalid) || k.Busy() {
		t.Fatalf("bad replacement: %s %+v", text(&k), k)
	}

	// A task that ended without a terminal record stops as incomplete.
	e := subsession.NewReplay(&Replay{})
	e.Apply(subsession.ReplayRead{Descriptor: d, Batch: subsession.Batch{Reset: true, Records: records(header, start, user)}})
	e.Apply(subsession.ReplayRead{Descriptor: d, TaskEnded: true})
	require.Thatf(t, e.Stopped && e.Incomplete && !e.Busy(), "task ended: %+v", e)
}

func TestReplayRetriesTransientReadFromLastGoodBatch(t *testing.T) {
	for _, err := range []error{context.DeadlineExceeded, driver.ErrUnavailable} {
		r := subsession.NewReplay(&Replay{})
		r.Apply(subsession.ReplayRead{Batch: subsession.Batch{Reset: true, Records: records(header, start, user)}})
		before := text(&r)
		r.Apply(subsession.ReplayRead{Err: err})
		require.That(t, !r.Stopped && r.Incomplete && errors.Is(r.Err, err) && text(&r) == before, "temporary read error ended the recording")
		r.Apply(subsession.ReplayRead{Batch: subsession.Batch{Records: records(reply, end)}})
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
	q := driver.RecordingRequest{Method: "audit.transcript", Version: 1, ID: fixtureID, BeforeRead: func(context.Context) error { return nil }}
	c := &fakeClient{raw: json.RawMessage(`{"cursor":"` + fixtureID + `","reset":true,"records":[` + header + `],"more":true,"partial":true}`)}
	page, err := BridgePage(t.Context(), c, q)
	require.Thatf(t, err == nil && page.Reset && page.More && len(page.Records) == 1 && page.Partial && page.Cursor == fixtureID, "read: %+v %v", page, err)
	b, _ := json.Marshal(c.got)
	require.Thatf(t, !strings.Contains(string(b), "/"), "request carries a path: %s", b)
	for _, raw := range []string{`{"cursor":"x","records":[]}`, `{"cursor":"` + fixtureID + `","records":[{"no":"type"}]}`, `[]`} {
		c.raw = json.RawMessage(raw)
		if _, err := BridgePage(t.Context(), c, q); subsession.Reason(err) != subsession.ReasonInvalid {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	bad := q
	bad.ID = "../x"
	_, err = BridgePage(t.Context(), c, bad)
	require.That(t, subsession.Reason(err) == subsession.ReasonInvalid, err)
	for readErr, want := range map[error]string{
		driver.ErrRecordingMissing:     subsession.ReasonMissing,
		driver.ErrRecordingDenied:      subsession.ReasonDenied,
		subsession.ErrInvalid:          subsession.ReasonInvalid,
		driver.ErrRecordingUnsupported: subsession.ReasonUnsupported,
		driver.ErrUnavailable:          subsession.ReasonFailed,
	} {
		c.raw, c.err = nil, readErr
		if _, err := BridgePage(t.Context(), c, q); subsession.Reason(err) != want {
			t.Fatalf("%s: %s", readErr, err)
		}
	}
	_, err = BridgePage(t.Context(), nil, q)
	require.That(t, subsession.Reason(err) == subsession.ReasonUnsupported && subsession.Reason(context.DeadlineExceeded) == subsession.ReasonFailed, "bridge errors")
}
