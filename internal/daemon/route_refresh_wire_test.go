//go:build linux

package daemon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// refreshNoiseFixture runs tests/fake_rpc.py as the Pi backend. Writing
// entries-noise makes it emit a non-UI event before answering get_entries, so
// the pre-send snapshot is overtaken without anything being written.
func refreshNoiseFixture(t *testing.T) edgeFixture {
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	require.NoError(t, err)
	return edgeBackendFixture(t, false, func(c *daemon.Config) { c.BackendConfigs[0].Bin = bin })
}

func (e edgeFixture) noise(t *testing.T, value string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(e.root, "entries-noise"), []byte(value), 0600))
}

// settle tells the fake Pi that its current run ended.
func (e edgeFixture) settle(t *testing.T) {
	t.Helper()
	pid, _ := e.piCalls(t)
	file, err := os.OpenFile(filepath.Join(e.root, fmt.Sprintf("control-%d.jsonl", pid)), os.O_APPEND|os.O_WRONLY, 0600)
	require.NoError(t, err)
	defer file.Close()
	_, err = fmt.Fprintln(file, `{"type":"agent_settled"}`)
	require.NoError(t, err)
}

func (e edgeFixture) submitNext(h, id, text string, v uint64) proto.OperationStatus {
	return callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: h, RouteID: e.pi, ExpectedSelectionVersion: &v, OperationID: id, Intent: "next", Text: text})
}

// The operation must stay pending (never failed) and nothing may be written.
func (e edgeFixture) holdsQueued(t *testing.T, id string, inputs []string) {
	t.Helper()
	deadline := time.Now().Add(600 * time.Millisecond)
	for time.Now().Before(deadline) {
		op := e.op(id)
		require.That(t, op.State == "queued", id, op)
		time.Sleep(50 * time.Millisecond)
	}
	_, got := e.piCalls(t)
	require.That(t, slices.Equal(got, inputs), got)
}

func TestPiNextConfirmsThinkingAfterOvertakenRefresh(t *testing.T) {
	for _, tc := range []struct{ events, state string }{
		{"1", "completed"},
		{"10", "failed"},
	} {
		t.Run(tc.state, func(t *testing.T) {
			t.Setenv("MOGU_TEST_THINKING_EVENTS", tc.events)
			e := refreshNoiseFixture(t)
			m := openEdgePi(e)
			v := localInput(m, e.pi, "change-thinking", "with high thinking")
			v.Thinking = "high"
			before := len(e.w.events)
			e.local(v)
			op := e.await(t, v.OperationID, tc.state)
			// Only the final failed receipt should surface a warning in the client.
			require.That(t, !eventSince(e.w, proto.EventSessionNotify, before), "settings retries must stay silent")
			setters := 0
			for _, row := range edgeRows(t, filepath.Join(e.root, "wire.jsonl")) {
				if cmd, ok := row["command"].(map[string]any); ok && cmd["type"] == "set_thinking_level" {
					setters++
				}
			}
			require.That(t, setters == 1, setters)
			_, inputs := e.piCalls(t)
			if tc.state == "failed" {
				require.That(t, op.Reason == "settings_unconfirmed" && len(inputs) == 0, op, inputs)
				return
			}
			require.That(t, slices.Equal(inputs, []string{v.Text}), inputs)
			row, ok := promptSettings(t, e.root)
			require.That(t, ok && row.Thinking == v.Thinking, row)
		})
	}
}

func TestPiNextSurvivesOvertakenRefresh(t *testing.T) {
	e := refreshNoiseFixture(t)
	m := openEdgePi(e)
	h, v := m.Session, m.SelectionVersion
	e.submit(h, e.pi, "warm", "first", v, "accepted")
	e.await(t, "warm", "completed")
	e.noise(t, "2")
	e.submit(h, e.pi, "next", "second", v, "accepted")
	e.await(t, "next", "completed")
	_, inputs := e.piCalls(t)
	require.That(t, slices.Equal(inputs, []string{"first", "second"}), inputs)
}

// Persistent overtaking must not surface as a failure: the same operation
// waits in the queue and is dispatched, once, after the noise stops.
func TestPiNextWaitsWhileRefreshKeepsLosing(t *testing.T) {
	e := refreshNoiseFixture(t)
	m := openEdgePi(e)
	h, v := m.Session, m.SelectionVersion
	e.submit(h, e.pi, "warm", "first", v, "accepted")
	e.await(t, "warm", "completed")
	e.noise(t, "always")
	op := e.submitNext(h, "next", "second", v)
	require.That(t, op.State == "queued", op)
	e.holdsQueued(t, "next", []string{"first"})
	op = e.submitNext(h, "later", "third", v)
	require.That(t, op.State == "queued", op)
	e.noise(t, "0")
	e.await(t, "next", "completed")
	e.await(t, "later", "completed")
	_, inputs := e.piCalls(t)
	require.That(t, slices.Equal(inputs, []string{"first", "second", "third"}), inputs)
}

func TestPiNextWaitingForRefreshCanBeCancelled(t *testing.T) {
	e := refreshNoiseFixture(t)
	m := openEdgePi(e)
	h, v := m.Session, m.SelectionVersion
	e.submit(h, e.pi, "warm", "first", v, "accepted")
	e.await(t, "warm", "completed")
	e.noise(t, "always")
	e.submitNext(h, "next", "second", v)
	waitFor(t, 5*time.Second, "next queued", func() bool { return e.op("next").State == "queued" })
	var op proto.OperationStatus
	e.w.call(proto.MethodSessionCancelPending, proto.OperationRef{Session: h, OperationID: "next"}, &op)
	require.That(t, op.State == "cancelled", op)
	e.noise(t, "0")
	time.Sleep(300 * time.Millisecond)
	require.That(t, e.op("next").State == "cancelled", e.op("next"))
	_, inputs := e.piCalls(t)
	require.That(t, slices.Equal(inputs, []string{"first"}), inputs)
}

// A run that starts between admission and the write queues the next input
// instead of failing it; the settled run dispatches it exactly once.
func TestPiNextQueuedWhenRunStartsBeforeWrite(t *testing.T) {
	e := refreshNoiseFixture(t)
	m := openEdgePi(e)
	h, v := m.Session, m.SelectionVersion
	e.submit(h, e.pi, "warm", "first", v, "accepted")
	e.await(t, "warm", "completed")
	e.noise(t, "run")
	op := e.submitNext(h, "next", "second", v)
	require.That(t, op.State == "queued", op)
	e.holdsQueued(t, "next", []string{"first"})
	e.settle(t)
	e.await(t, "next", "completed")
	_, inputs := e.piCalls(t)
	require.That(t, slices.Equal(inputs, []string{"first", "second"}), inputs)
}

// A queue waiting only for its settlement timer has no wake-up once the
// writer dies; it must stay recoverable through session.resumePending.
func TestPiNextWaitingPausesWhenWriterExits(t *testing.T) {
	e := refreshNoiseFixture(t)
	m := openEdgePi(e)
	h, v := m.Session, m.SelectionVersion
	e.submit(h, e.pi, "warm", "first", v, "accepted")
	e.await(t, "warm", "completed")
	e.noise(t, "always")
	op := e.submitNext(h, "next", "second", v)
	require.That(t, op.State == "queued", op)
	pid, _ := e.piCalls(t)
	require.That(t, pid > 1, "missing fake Pi PID", pid)
	require.NoError(t, syscall.Kill(pid, syscall.SIGKILL)) // the fixture's own process
	e.w.until(h, 5*time.Second, func(s proto.Snapshot) bool { return s.Meta.QueuePaused })
	require.That(t, e.op("next").State == "queued", e.op("next"))
	_, inputs := e.piCalls(t)
	require.That(t, slices.Equal(inputs, []string{"first"}), inputs)
	e.noise(t, "0")
	e.w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: h}, nil)
	e.await(t, "next", "completed")
	_, inputs = e.piCalls(t)
	require.That(t, slices.Equal(inputs, []string{"first", "second"}), inputs)
}

func TestPiSteerAndFollowUpWhileStreaming(t *testing.T) {
	e := refreshNoiseFixture(t)
	m := openEdgePi(e)
	h, v := m.Session, m.SelectionVersion
	e.submit(h, e.pi, "warm", "first", v, "accepted")
	e.await(t, "warm", "completed")
	e.submit(h, e.pi, "run", "/fixture-hold", v, "accepted")
	e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Busy })
	e.noise(t, "always")
	for _, intent := range []string{"steer", "followUp"} {
		op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: h, RouteID: e.pi, ExpectedSelectionVersion: &v, OperationID: intent, Intent: intent, Text: intent})
		require.That(t, op.State == "accepted", intent, op)
	}
	waitFor(t, 3*time.Second, "queued prompts", func() bool {
		_, inputs := e.piCalls(t)
		return len(inputs) == 4
	})
	_, inputs := e.piCalls(t)
	require.That(t, slices.Equal(inputs, []string{"first", "/fixture-hold", "steer", "followUp"}), inputs)
}
