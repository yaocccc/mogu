//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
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
	bin := fixtureScript(t, fakeRPCScript)
	return edgeBackendFixture(t, func(c *daemon.Config) { c.BackendConfigs[0].Bin = bin })
}

func warmRefreshFixture(t *testing.T) (edgeFixture, string, uint64) {
	t.Helper()
	e := refreshNoiseFixture(t)
	m := e.warmPi(t, "warm", "first")
	return e, m.Session, m.SelectionVersion
}

func (e edgeFixture) noise(t *testing.T, value string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(e.root, "entries-noise"), []byte(value), 0600))
}

// settle tells the fake Pi that its current run ended.
func (e edgeFixture) settle(t *testing.T) {
	t.Helper()
	pid, _ := e.piCalls(t)
	e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)}, `{"type":"agent_settled"}`)
}

func (e edgeFixture) requirePiInputs(t *testing.T, want ...string) {
	t.Helper()
	_, got := e.piCalls(t)
	require.That(t, slices.Equal(got, want), got)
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
	e.requirePiInputs(t, inputs...)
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

func TestPiNextIgnoresTurnDuringPreflight(t *testing.T) {
	e, h, v := warmRefreshFixture(t)
	ref := e.piControlRef(t)
	observer := recoveryPeer(t, e.fixture)
	// Hold get_entries open until the actor has seen the unrelated turn.
	// Unlink the FIFO so the retried snapshot can read idle normally.
	path := filepath.Join(e.root, "entries-noise")
	require.NoError(t, syscall.Mkfifo(path, 0600))
	id := e.w.send(proto.MethodSessionSubmit, proto.SubmitParams{Session: h, RouteID: e.pi, ExpectedSelectionVersion: &v, OperationID: "next", Intent: "next", Text: "/controller-late-start"})
	var gate *os.File
	waitFor(t, 3*time.Second, "preflight get_entries", func() bool {
		gate, _ = os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		return gate != nil
	})
	defer gate.Close()
	require.NoError(t, os.Remove(path))
	e.control(t, ref, `{"type":"agent_start"}`, `{"type":"agent_settled"}`, `{"type":"fixture_marker","name":"other settled"}`)
	observer.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == "other settled" })
	op := callResult[proto.OperationStatus](observer, proto.MethodOperationsGet, proto.OperationRef{OperationID: "next"})
	require.That(t, op.State == "registered", op)
	e.requirePiInputs(t, "first")
	require.NoError(t, gate.Close())
	err := e.w.wait(id, &op)
	require.That(t, err == nil && op.State == "accepted", err, op)
	// Idle alone cannot complete this ACK while its start is withheld.
	for deadline := time.Now().Add(600 * time.Millisecond); time.Now().Before(deadline); {
		op = e.op("next")
		require.That(t, op.State == "accepted", op)
		time.Sleep(50 * time.Millisecond)
	}
	e.control(t, ref, `{"type":"agent_start"}`, `{"type":"fixture_marker","name":"own start"}`)
	observer.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == "own start" })
	op = e.op("next")
	require.That(t, op.State == "accepted", op)
	e.settle(t)
	e.await(t, "next", "completed")
	e.requirePiInputs(t, "first", "/controller-late-start")
}

func TestPiNextSettledBeforePromptACK(t *testing.T) {
	e, h, v := warmRefreshFixture(t)
	observer := recoveryPeer(t, e.fixture)
	id := e.w.send(proto.MethodSessionSubmit, proto.SubmitParams{Session: h, RouteID: e.pi, ExpectedSelectionVersion: &v, OperationID: "next", Intent: "next", Text: "/controller-before-ack"})
	observer.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == "draft sent" })
	ref := e.piControlRef(t)
	e.control(t, ref, `{"type":"agent_settled"}`, `{"type":"fixture_marker","name":"own settlement"}`)
	observer.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Name == "own settlement" })
	op := callResult[proto.OperationStatus](observer, proto.MethodOperationsGet, proto.OperationRef{OperationID: "next"})
	require.That(t, op.State == "send_attempting", op)
	e.control(t, ref, `{"type":"fixture_prompt_response","success":true,"data":{"disposition":"started"}}`)
	err := e.w.wait(id, &op)
	require.That(t, err == nil && op.State == "accepted", err, op)
	e.await(t, "next", "completed")
	e.requirePiInputs(t, "first", "/controller-before-ack")
}

func TestPiNextSurvivesOvertakenRefresh(t *testing.T) {
	e, h, v := warmRefreshFixture(t)
	e.noise(t, "2")
	e.submitCompleted(t, h, e.pi, "next", "second", v)
	e.requirePiInputs(t, "first", "second")
}

// Persistent overtaking must not surface as a failure: the same operation
// waits in the queue and is dispatched, once, after the noise stops.
func TestPiNextWaitsWhileRefreshKeepsLosing(t *testing.T) {
	e, h, v := warmRefreshFixture(t)
	e.noise(t, "always")
	op := e.submitNext(h, "next", "second", v)
	require.That(t, op.State == "queued", op)
	e.holdsQueued(t, "next", []string{"first"})
	op = e.submitNext(h, "later", "third", v)
	require.That(t, op.State == "queued", op)
	e.noise(t, "0")
	e.await(t, "next", "completed")
	e.await(t, "later", "completed")
	e.requirePiInputs(t, "first", "second", "third")
}

func TestPiNextWaitingForRefreshCanBeCancelled(t *testing.T) {
	e, h, v := warmRefreshFixture(t)
	e.noise(t, "always")
	e.submitNext(h, "next", "second", v)
	waitFor(t, 5*time.Second, "next queued", func() bool { return e.op("next").State == "queued" })
	op := callResult[proto.OperationStatus](e.w, proto.MethodSessionCancelPending, proto.OperationRef{Session: h, OperationID: "next"})
	require.That(t, op.State == "cancelled", op)
	e.noise(t, "0")
	time.Sleep(300 * time.Millisecond)
	require.That(t, e.op("next").State == "cancelled", e.op("next"))
	e.requirePiInputs(t, "first")
}

// A run that starts between admission and the write queues the next input
// instead of failing it; the settled run dispatches it exactly once.
func TestPiNextQueuedWhenRunStartsBeforeWrite(t *testing.T) {
	e, h, v := warmRefreshFixture(t)
	e.noise(t, "run")
	op := e.submitNext(h, "next", "second", v)
	require.That(t, op.State == "queued", op)
	e.holdsQueued(t, "next", []string{"first"})
	e.settle(t)
	e.await(t, "next", "completed")
	e.requirePiInputs(t, "first", "second")
}

// A queue waiting only for its settlement timer has no wake-up once the
// writer dies; it must stay recoverable through session.resumePending.
func TestPiNextWaitingPausesWhenWriterExits(t *testing.T) {
	e, h, v := warmRefreshFixture(t)
	e.noise(t, "always")
	op := e.submitNext(h, "next", "second", v)
	require.That(t, op.State == "queued", op)
	pid, _ := e.piCalls(t)
	require.That(t, pid > 1, "missing fake Pi PID", pid)
	require.NoError(t, syscall.Kill(pid, syscall.SIGKILL)) // the fixture's own process
	e.w.until(h, 5*time.Second, func(s proto.Snapshot) bool { return s.Meta.QueuePaused })
	require.That(t, e.op("next").State == "queued", e.op("next"))
	e.requirePiInputs(t, "first")
	e.noise(t, "0")
	e.w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: h}, nil)
	e.await(t, "next", "completed")
	e.requirePiInputs(t, "first", "second")
}

func TestPiSteerAndFollowUpWhileStreaming(t *testing.T) {
	e, h, v := warmRefreshFixture(t)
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
	e.requirePiInputs(t, "first", "/fixture-hold", "steer", "followUp")
}
