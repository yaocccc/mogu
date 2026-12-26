package runtime

import (
	"io"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestInvalidFrameResync(t *testing.T) {
	t.Parallel()
	// Put the two bytes of a valid escaped backslash on opposite sides of
	// the reader boundary, then lose a backslash in the following long line.
	const start = `{"type":"message_update","detail":"`
	prefix := start + strings.Repeat("x", frameFragmentSize-len(start)-1)
	tail := strings.Repeat("长输出", frameFragmentSize)
	frames := []string{
		`{"type":"response","id":"one","success":true,"data":1}`,
		prefix + `\\ ` + tail + `"}`,
		prefix + `\ ` + tail + `"}`,
		`{"id":"bad","type":"response","command":"prompt","success":false,"error":"demo-token\ invalid"}`,
		`{"type":"message_end"}`,
		`{"type":"response","id":"two","success":true,"data":2}`,
	}
	one, bad, two := make(chan reply, 1), make(chan reply, 1), make(chan reply, 1)
	c := &Client{
		stdout:   io.NopCloser(strings.NewReader(strings.Join(frames, "\n"))),
		incoming: make(chan Event, len(frames)),
		pending: map[string]pendingCall{
			"one": {ch: one},
			"bad": {command: "prompt", ch: bad},
			"two": {ch: two},
		},
	}
	require.NoError(t, c.readFrames(nativeFrameLimit))
	require.That(t, len(one) == 1 && string((<-one).data) == "1" && len(two) == 1 && string((<-two).data) == "2", "lost valid responses")
	require.That(t, len(c.incoming) >= 3 && string((<-c.incoming).Data) == frames[1], "lost first event")
	e := <-c.incoming
	require.That(t, e.Data == nil && e.Err == ErrInvalidFrame && e.FrameDiagnostic() == "invalid Pi stdout frame", e.Err)
	require.That(t, len(bad) == 1, "malformed response left prompt waiting")
	r := <-bad
	require.That(t, r.data == nil && r.err == e.Err, "malformed ACK must be unconfirmed", r.err)
	require.That(t, len(c.incoming) == 1 && string((<-c.incoming).Data) == frames[4], "lost subsequent event")
}

func TestInvalidFrameNeedsUniqueResponse(t *testing.T) {
	t.Parallel()
	for name, line := range map[string]string{
		"nested":    `{"data":{"type":"response","id":"one"},"bad":`,
		"event":     `{"id":"one","type":"extension_ui_request","title":"\ "}`,
		"partial":   `{"type":"response","id":"one`,
		"missing":   `{"id":"one","data":"\ "}`,
		"duplicate": `{"type":"response","id":"one","id":"two","data":`,
		"conflict":  `{"type":"response","id":"one","type":"message","data":`,
		"alias":     `{"type":"response","id":"one","ID":"two","data":`,
		"command":   `{"type":"response","id":"one","command":"abort","data":`,
		"combined":  `{"type":"response","id":"one"}{"type":"response","id":"two"}`,
		"late":      `{"pad":"` + strings.Repeat("x", frameFragmentSize) + `","type":"response","id":"one","data":`,
	} {
		t.Run(name, func(t *testing.T) {
			one, two := make(chan reply, 1), make(chan reply, 1)
			c := &Client{incoming: make(chan Event, 1), pending: map[string]pendingCall{
				"one": {command: "prompt", ch: one},
				"two": {command: "prompt", ch: two},
			}}
			c.handleFrame([]byte(line))
			require.That(t, len(one)+len(two) == 0 && len(c.incoming) == 1 && (<-c.incoming).Err == ErrInvalidFrame, "ambiguous frame intercepted a call")
		})
	}
}

func TestInvalidFrameBurst(t *testing.T) {
	t.Parallel()
	ch := make(chan reply, 1)
	c := &Client{incoming: make(chan Event, 1003), pending: map[string]pendingCall{"one": {ch: ch}}}
	for range 1000 {
		c.handleFrame([]byte("not JSON"))
	}
	c.handleFrame([]byte(`{"type":"response","id":"one","success":true,"data":"\ "}`))
	require.That(t, len(ch) == 1 && (<-ch).err == ErrInvalidFrame, "coalesced a lost response")
	c.handleFrame([]byte(`{"type":"agent_start"}`))
	c.handleFrame([]byte("not JSON"))
	require.That(t, len(c.incoming) == 3, "expected one diagnostic per burst", len(c.incoming))
	for _, want := range []error{ErrInvalidFrame, nil, ErrInvalidFrame} {
		require.That(t, (<-c.incoming).Err == want, "diagnostics out of order")
	}
}
