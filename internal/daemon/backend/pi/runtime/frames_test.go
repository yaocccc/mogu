package runtime

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/yaocccc/mogu/internal/require"
)

// The peer may consume the complete line and respond before our Write
// returns. Model consumption and the return from the syscall independently.
type eagerPeer struct {
	bytes.Buffer
	consumed, release chan struct{}
}

func (p *eagerPeer) Write(data []byte) (int, error) {
	n, err := p.Buffer.Write(data)
	if bytes.Contains(data, []byte{'\n'}) {
		close(p.consumed)
		<-p.release
	}
	return n, err
}

func (*eagerPeer) Close() error { return nil }

func TestPromptStartBeforeWriteReturns(t *testing.T) {
	for _, when := range []string{"early-ack", "late-ack"} {
		t.Run(when, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				in := &eagerPeer{consumed: make(chan struct{}), release: make(chan struct{})}
				c := &Client{
					stdin: in, incoming: make(chan Event, 2), stopWrites: make(chan struct{}),
					writes: make(chan *writeRequest, 1), writeDone: make(chan struct{}),
					pending: make(map[string]pendingCall),
				}
				go c.writeLoop()
				defer c.StopWrites()
				written, result := make(chan struct{}), make(chan error, 1)
				go func() {
					_, _, err := c.CallNotified(t.Context(), map[string]any{"type": "prompt"}, func() { close(written) }, "local-only")
					result <- err
				}()
				<-in.consumed
				require.That(t, in.String() == `{"id":"mogu-1","type":"prompt"}`+"\n", in.String())
				const ack = `{"type":"response","id":"mogu-1","command":"prompt","success":true,"data":{"disposition":"started"}}`
				frames := `{"type":"agent_start"}
{"type":"agent_settled"}
`
				if when == "early-ack" {
					frames += ack
				}
				c.stdout = io.NopCloser(strings.NewReader(frames))
				require.NoError(t, c.readFrames(nativeFrameLimit))
				start, end := <-c.incoming, <-c.incoming
				select {
				case <-written:
					t.Error("released admission before the write returned")
				default:
				}
				close(in.release)
				<-written
				if when == "late-ack" {
					synctest.Wait()
					require.That(t, len(result) == 0, "lifecycle cannot substitute for ACK")
					c.handleFrame([]byte(ack))
				}
				require.NoError(t, <-result)
				require.That(t, start.AfterPrompt == "local-only" && end.AfterPrompt == "", "lost fast start", start.AfterPrompt)
			})
		})
	}
}

func TestPromptWriteBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const start = `{"type":"agent_start","afterPrompt":"spoof"}` + "\n"
		in := &gatedStdin{release: make(chan struct{}), exit: make(chan struct{})}
		c := &Client{
			stdin: in, stdout: io.NopCloser(strings.NewReader(start + start)),
			incoming: make(chan Event), done: in.exit, stop: make(chan struct{}),
			stopWrites: make(chan struct{}), writes: make(chan *writeRequest, 1),
			writeDone: make(chan struct{}), pending: make(map[string]pendingCall),
		}
		go c.writeLoop()
		defer c.StopWrites()
		prompt := func(op string, steer bool) <-chan error {
			t.Helper()
			call := map[string]any{"type": "prompt"}
			if steer {
				call["streamingBehavior"] = "steer"
			}
			result := make(chan error, 1)
			go func() {
				_, _, err := c.CallNotified(t.Context(), call, nil, op)
				result <- err
			}()
			synctest.Wait()
			return result
		}

		// Both starts are already in the same stdout read while stdin is
		// blocked. Hold delivery of the first until the write completes.
		first := prompt("fresh", false)
		read := make(chan error, 1)
		go func() { read <- c.readFrames(nativeFrameLimit) }()
		synctest.Wait()
		require.That(t, in.writes == 1 && in.lines == 0 && c.EnqueuedEvents() == 0)
		close(in.release)
		synctest.Wait()
		for range 2 {
			ev := <-c.incoming
			require.That(t, ev.AfterPrompt == "", "pre-write start acquired new ownership", ev.AfterPrompt)
		}
		require.NoError(t, <-read)

		// A genuine pre-ACK start is eligible. A steer does not advance
		// the primary write boundary.
		c.incoming = make(chan Event, 1)
		for i, id := range []string{"mogu-1", "mogu-2"} {
			result := first
			if i == 1 {
				result = prompt("steer", true)
			}
			c.stdout = io.NopCloser(strings.NewReader(start + `{"id":"` + id + `","type":"response","success":true}`))
			require.NoError(t, c.readFrames(nativeFrameLimit))
			ev := <-c.incoming
			require.That(t, ev.AfterPrompt == "fresh", ev.AfterPrompt)
			require.NoError(t, <-result)
		}
		require.That(t, in.writes == 3 && in.lines == 2 && c.EnqueuedEvents() == 4)
	})
}

// A short raw read can be hidden inside ReadSlice. Wait for the reader to
// block on the next fill before advancing the primary write marker.
func TestPromptWriteBoundarySplitFrame(t *testing.T) {
	const start = `{"type":"agent_start","turnId":"other"}`
	const fresh = `{"type":"agent_start"}` + "\n"
	const limit = 2 * frameFragmentSize
	for _, tc := range []struct {
		name, before, after string
	}{
		{"short", start[:1], start[1:] + "\n" + fresh + fresh},
		{"buffered-tail", fresh + start, "\n" + fresh + fresh},
		{"fragment", start + strings.Repeat(" ", frameFragmentSize), "\n" + fresh + fresh},
		{"drain", strings.Repeat("x", 2*limit), "\n" + fresh + fresh},
		{"eof", start[:1], start[1:]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, w := io.Pipe()
				c := &Client{stdout: r, incoming: make(chan Event, 8)}
				c.lastPrompt.Store(new("prior"))
				done := make(chan error, 1)
				go func() { done <- c.readFrames(limit) }()
				_, err := io.WriteString(w, tc.before)
				require.NoError(t, err)
				synctest.Wait()
				c.lastPrompt.Store(new("fresh"))
				_, err = io.WriteString(w, tc.after)
				require.NoError(t, err)
				require.NoError(t, w.Close())
				require.NoError(t, <-done)
				close(c.incoming)
				if tc.name == "buffered-tail" {
					require.That(t, (<-c.incoming).AfterPrompt == "prior")
				}
				first := <-c.incoming
				if tc.name == "drain" {
					require.That(t, errors.Is(first.Err, ErrFrameTooLarge), first.Err)
				} else {
					require.That(t, first.AfterPrompt == "prior", "split start marker", first.AfterPrompt)
				}
				if tc.name != "eof" {
					for range 2 {
						ev := <-c.incoming
						require.That(t, ev.AfterPrompt == "fresh", "same-fill marker", ev.AfterPrompt)
					}
				}
				require.That(t, len(c.incoming) == 0)
			})
		})
	}
}

func TestReadFramesLimitAndResync(t *testing.T) {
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
