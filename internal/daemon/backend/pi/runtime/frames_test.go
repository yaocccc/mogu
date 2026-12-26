package runtime

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestReadFramesLimitAndResync(t *testing.T) {
	t.Parallel()
	const limit = 128 << 10
	exact := `{"type":"message"}` + strings.Repeat(" ", limit-len(`{"type":"message"}`))
	// More than one reader fragment beyond the limit. Neither the embedded
	// response nor the event's own ID may intercept the second call.
	event := `{"data":{"type":"response","id":"two"},"id":"two","type":"message","body":"` + strings.Repeat("x", 3*limit) + `"}`
	response := `{"id":"one","type":"response","success":false,"error":"` + strings.Repeat("x", limit) + `"}`
	frames := []string{
		exact,
		exact + " ",
		event,
		response,
		`{"type":"response","id":"two","success":true,"data":42}`,
		"{\"type\":\"agent_end\"}\r",
		`{"type":"agent_settled"}`, // A final frame need not end in LF.
	}
	one, two := make(chan reply, 1), make(chan reply, 1)
	c := &Client{
		stdout:   io.NopCloser(strings.NewReader(strings.Join(frames, "\n"))),
		incoming: make(chan Event, len(frames)+1),
		pending: map[string]pendingCall{
			"one": {command: "get_entries", ch: one},
			"two": {command: "get_state", ch: two},
		},
	}
	require.NoError(t, c.readFrames(limit))
	require.Thatf(t, len(c.incoming) == 5 && len(one) == 1 && len(two) == 1, "events=%d replies=%d/%d", len(c.incoming), len(one), len(two))
	r := <-one
	require.Thatf(t, errors.Is(r.err, ErrFrameTooLarge) && r.data == nil, "oversized response became an acknowledgement: %+v", r)
	r = <-two
	require.Thatf(t, r.err == nil && string(r.data) == "42", "second call: %+v", r)
	for i, want := range []string{exact, "", "", `{"type":"agent_end"}`, `{"type":"agent_settled"}`} {
		e := <-c.incoming
		require.Thatf(t, string(e.Data) == want && !(want == "" && !errors.Is(e.Err, ErrFrameTooLarge)) && !(want != "" && e.Err != nil), "event %d: bytes=%d error=%v", i, len(e.Data), e.Err)
	}
}

func TestReadFramesOversizedTail(t *testing.T) {
	t.Parallel()
	for _, terminal := range []error{nil, os.ErrClosed} {
		// Response fields after the bounded prefix cannot identify a call.
		input := `{"data":"` + strings.Repeat("x", 100<<10) + `","type":"response","id":"one"}`
		var src io.Reader = strings.NewReader(input)
		if terminal != nil {
			src = io.MultiReader(src, locallyClosedPipe{})
		}
		ch := make(chan reply, 1)
		c := &Client{stdout: io.NopCloser(src), incoming: make(chan Event, 2), pending: map[string]pendingCall{"one": {ch: ch}}}
		err := c.readFrames(1024)
		require.Thatf(t, errors.Is(err, terminal), "drain error=%v want %v", err, terminal)
		require.That(t, len(ch) == 0 && len(c.incoming) == 1 && errors.Is((<-c.incoming).Err, ErrFrameTooLarge), "unidentified oversized frame must report a single event error, not complete a call")
	}
}
