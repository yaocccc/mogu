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

func warmRefreshFixture(t *testing.T) (edgeFixture, string) {
	t.Helper()
	e := refreshNoiseFixture(t)
	m := e.warmPi(t, "warm", "first")
	// The noise marker belongs to preflight, not the prior turn's history read.
	waitFor(t, 3*time.Second, "warm history drained", func() bool { return e.s.SessionRefreshIdle(m.Session) })
	return e, m.Session
}

func (e edgeFixture) noise(t *testing.T, value string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(e.root, "entries-noise"), []byte(value), 0600))
}

// settle tells the fake Pi that its current run completed.
func (e edgeFixture) settle(t *testing.T) {
	t.Helper()
	pid, _ := e.piCalls(t)
	e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)},
		`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"settled"}]}}`,
		`{"type":"agent_settled"}`)
}

func (e edgeFixture) requirePiInputs(t *testing.T, want ...string) {
	t.Helper()
	_, got := e.piCalls(t)
	require.That(t, slices.Equal(got, want), got)
}

func (e edgeFixture) submitNext(h, id, text string) proto.OperationStatus {
	return callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: h, RouteID: e.pi, OperationID: id, Text: text})
}

// Preflight already registered this ID. Later idle evidence may authorize a
// fresh submission, never another attempt at this failed one.
func (e edgeFixture) requireWriterBusy(t *testing.T, h string) proto.OperationStatus {
	t.Helper()
	op := e.submitNext(h, "next", "second")
	require.That(t, op.State == "failed" && op.Reason == "writer_busy" && op.Seq == 8 && e.op("next") == op, op)
	e.requirePiInputs(t, "first")
	return op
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
	e, h := warmRefreshFixture(t)
	ref := e.piControlRef(t)
	observer := recoveryPeer(t, e.fixture)
	// Hold get_entries open until the actor has seen the unrelated turn.
	// Unlink the FIFO so the retried snapshot can read idle normally.
	path := filepath.Join(e.root, "entries-noise")
	require.NoError(t, syscall.Mkfifo(path, 0600))
	id := e.w.send(proto.MethodSessionSubmit, proto.SubmitParams{Session: h, RouteID: e.pi, OperationID: "next", Text: "/controller-late-start"})
	var gate *os.File
	waitFor(t, 3*time.Second, "preflight get_entries", func() bool {
		gate, _ = os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		return gate != nil
	})
	defer gate.Close()
	require.NoError(t, os.Remove(path))
	e.control(t, ref, `{"type":"agent_start"}`, `{"type":"agent_settled"}`, `{"type":"fixture_marker","name":"other settled"}`)
	observer.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.NativeName == "other settled" })
	op := callResult[proto.OperationStatus](observer, proto.MethodOperationsGet, proto.OperationRef{OperationID: "next"})
	require.That(t, op.State == "registered", op)
	requireSubmitBusy(observer, proto.SubmitParams{Session: h, RouteID: e.pi, OperationID: "overlap", Text: "not during preflight"})
	abort := observer.wait(observer.send(proto.MethodSessionAbort, proto.SessionRef{Session: h, Operation: "next"}), nil)
	require.That(t, abort != nil && abort.Reason == "dispatch_pending" && commands(t, e.root, "abort") == 0, abort)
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
	observer.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.NativeName == "own start" })
	op = e.op("next")
	require.That(t, op.State == "accepted", op)
	e.settle(t)
	e.await(t, "next", "completed")
	e.requirePiInputs(t, "first", "/controller-late-start")
}

// The ledger is already send_attempting while the adapter applies settings.
// A run starting in that interval cannot belong to the unwritten prompt,
// even if the reader only sees the start's final LF after the write.
func TestPiRunBeforePromptWrite(t *testing.T) {
	for _, tc := range []struct {
		name, display, stop string
	}{
		{"unkeyed", "", "stop"},
		{"display", `,"turnId":"other"`, "error"},
		{"split-start", "", ""},
		{"split-retry", "", ""},
		{"compaction", "", "stop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, events := notifyFixture(t)
			h := e.warmPi(t, "warm", "first").Session
			events.next(t, "turn.completed")
			waitFor(t, 3*time.Second, "warm history drained", func() bool { return e.s.SessionRefreshIdle(h) })
			ref := e.piControlRef(t)
			observer := recoveryPeer(t, e.fixture)
			path := filepath.Join(e.root, "hold-prompt-settings")
			require.NoError(t, syscall.Mkfifo(path, 0600))
			prompt := "/controller-late-start"
			if tc.name == "compaction" {
				prompt = "/fixture-handled"
			}
			id := e.w.send(proto.MethodSessionSubmit, proto.SubmitParams{Session: h, RouteID: e.pi, Thinking: "high", OperationID: "next", Text: prompt})
			var gate *os.File
			waitFor(t, 3*time.Second, "adapter setting thinking", func() bool {
				gate, _ = os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
				return gate != nil
			})
			defer gate.Close()
			require.NoError(t, os.Remove(path))
			op := callResult[proto.OperationStatus](observer, proto.MethodOperationsGet, proto.OperationRef{OperationID: "next"})
			require.That(t, op.State == "send_attempting", op)
			check := func(phase string, compacting bool) {
				t.Helper()
				e.control(t, ref, `{"type":"extension_ui_request","method":"setStatus","statusKey":"fence","statusText":"`+phase+`"}`)
				s := observer.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Statuses["fence"] == phase })
				if s.Meta.Working.Active || s.Meta.WorkingStartedAt != 0 {
					t.Error("foreign progress credited to prompt", phase, s.Meta.Working.Active, s.Meta.WorkingStartedAt)
				}
				if s.Meta.Compacting != compacting {
					t.Errorf("%s: compacting=%t, want %t", phase, s.Meta.Compacting, compacting)
				}
			}
			if tc.name == "split-start" || tc.name == "split-retry" {
				_, err := gate.WriteString(tc.name)
				require.NoError(t, err)
			} else {
				if tc.name == "compaction" {
					// No compaction_end: only settlement resets session state.
					e.control(t, ref, `{"type":"agent_start"}`, `{"type":"compaction_start"}`)
					check("prior-compaction", true)
				} else {
					e.control(t, ref, `{"type":"agent_start"`+tc.display+`}`, `{"type":"turn_start"}`)
					check("prior-start", false)
					e.control(t, ref, `{"type":"fixture_marker","name":"other active"}`)
					check("prior-name", false)
				}
				e.control(t, ref,
					`{"type":"message_end","message":{"role":"assistant","stopReason":"`+tc.stop+`","content":[{"type":"text","text":"foreign"}]}}`,
					`{"type":"agent_settled"`+tc.display+`}`)
				check("prior-end", false)
			}
			e.requirePiInputs(t, "first")
			require.NoError(t, gate.Close())
			e.w.mustWait(id, &op)
			e.requirePiInputs(t, "first", prompt)
			if tc.name == "split-start" {
				observer.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.NativeName == "split settled" })
			} else if tc.name == "split-retry" {
				// A new display ID does not end the old run or start our prompt.
				e.control(t, ref, `{"type":"agent_start","turnId":"retry"}`, `{"type":"turn_start"}`)
				check("retry", false)
			}
			events.quiet(t)
			current := e.op("next")
			require.That(t, current == op && op.Reason == "" && !op.NotDelivered, op, current)
			m := observer.snapshot(h).Meta
			if m.Compacting || m.Busy != (op.State == "accepted") || m.Working.Active || m.WorkingStartedAt != 0 {
				t.Errorf("%s: compacting=%t busy=%t working=%t started=%d", op.State, m.Compacting, m.Busy, m.Working.Active, m.WorkingStartedAt)
			}
			if tc.name == "compaction" {
				require.That(t, op.State == "completed", op)
			} else {
				require.That(t, op.State == "accepted", op)
				abort := observer.wait(observer.send(proto.MethodSessionAbort, proto.SessionRef{Session: h, Operation: "next"}), nil)
				aborts := commands(t, e.root, "abort")
				require.That(t, abort != nil && abort.Reason == "dispatch_pending" && aborts == 0, abort, aborts)
				if tc.name == "split-retry" {
					e.control(t, ref, `{"type":"agent_settled","turnId":"retry"}`)
					check("retry-settled", false)
				}
				e.control(t, ref, `{"type":"agent_start"}`, `{"type":"turn_start"}`)
				observer.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Working.Active && s.Meta.WorkingStartedAt != 0 })
				e.settle(t)
				e.await(t, "next", "completed")
				ev := events.next(t, "turn.completed")
				require.That(t, ev.Turn != nil && ev.Turn.Input == "/controller-late-start" && ev.Turn.Output == "settled", ev)
				e.requirePiInputs(t, "first", "/controller-late-start")
			}
			e.submitCompleted(t, h, e.pi, "after", "after")
			e.requirePiInputs(t, "first", prompt, "after")
			ev := events.next(t, "turn.completed")
			require.That(t, ev.Turn != nil && ev.Turn.Input == "after" && ev.Turn.Output == "Fixture prompt completed", ev)
		})
	}
}

func TestPiAbortBeforeStart(t *testing.T) {
	e := refreshNoiseFixture(t)
	h := e.newEdgeSession(e.pi, "first").Session
	op := e.submitNext(h, "first", "/controller-late-start")
	require.That(t, op.State == "accepted", op)
	ref := e.piControlRef(t)
	// An unpaired end is not evidence that this prompt ran.
	e.control(t, ref, `{"type":"agent_settled","aborted":true}`, `{"type":"fixture_marker","name":"no start"}`)
	e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.NativeName == "no start" })
	for _, target := range []string{"first", ""} {
		err := e.w.wait(e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: h, Operation: target}), nil)
		require.That(t, err != nil && err.Reason == "dispatch_pending" && commands(t, e.root, "abort") == 0, err)
	}
	require.That(t, e.op("first") == op && e.w.snapshot(h).Meta.Busy, op)
	e.control(t, ref, `{"type":"agent_start"}`, `{"type":"fixture_marker","name":"started"}`)
	e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.NativeName == "started" })
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, Operation: "first"}, nil)
	stopped := e.await(t, "first", "failed")
	require.That(t, stopped.Reason == "interrupted" && commands(t, e.root, "abort") == 1, stopped)
	e.requirePiInputs(t, "/controller-late-start")
}

func TestPiNextSettledBeforePromptACK(t *testing.T) {
	e, h := warmRefreshFixture(t)
	observer := recoveryPeer(t, e.fixture)
	id := e.w.send(proto.MethodSessionSubmit, proto.SubmitParams{Session: h, RouteID: e.pi, OperationID: "next", Text: "/controller-before-ack"})
	observer.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.NativeName == "draft sent" })
	ref := e.piControlRef(t)
	e.control(t, ref, `{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"settled"}]}}`, `{"type":"agent_settled"}`, `{"type":"fixture_marker","name":"own settlement"}`)
	observer.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.NativeName == "own settlement" })
	op := callResult[proto.OperationStatus](observer, proto.MethodOperationsGet, proto.OperationRef{OperationID: "next"})
	require.That(t, op.State == "send_attempting", op)
	requireSubmitBusy(observer, proto.SubmitParams{Session: h, RouteID: e.pi, OperationID: "overlap", Text: "not before ACK"})
	e.control(t, ref, `{"type":"fixture_prompt_response","success":true,"data":{"disposition":"started"}}`)
	err := e.w.wait(id, &op)
	require.That(t, err == nil && op.State == "accepted", err, op)
	e.await(t, "next", "completed")
	e.requirePiInputs(t, "first", "/controller-before-ack")
}

func TestPiNextSurvivesOvertakenRefresh(t *testing.T) {
	e, h := warmRefreshFixture(t)
	e.noise(t, "2")
	e.submitCompleted(t, h, e.pi, "next", "second")
	e.requirePiInputs(t, "first", "second")
}

func TestPiNextRefusesPersistentRefreshNoise(t *testing.T) {
	e, h := warmRefreshFixture(t)
	e.noise(t, "always")
	op := e.requireWriterBusy(t, h)
	e.noise(t, "0")
	require.That(t, e.submitNext(h, "next", "second") == op, "idle replay retried failed preflight")
	e.submitCompleted(t, h, e.pi, "later", "third")
	require.That(t, e.op("next") == op, "fresh submit changed failed receipt")
	e.requirePiDelivery(t, []string{"first", "third"})
}

func TestPiNextRefusesNativeBusyWithoutObservedRun(t *testing.T) {
	e, h := warmRefreshFixture(t)
	gate := filepath.Join(e.root, "hold-controller-idle")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	op := e.requireWriterBusy(t, h)
	waitFixtureMarker(t, 2*time.Second, "writer idle check", e.root, "controller-idle-probed")
	require.NoError(t, os.Remove(gate))
	m := e.w.snapshot(h).Meta
	require.That(t, !m.Busy && len(m.PendingOperations) == 0, m)
	e.w.fails(proto.CodeConflict, proto.MethodSessionSubmit, localInput(m, e.pi, "next", "changed"))
	require.That(t, e.submitNext(h, "next", "second") == op, "conflict changed failed receipt")
	e.requirePiInputs(t, "first")
}

// An unrelated run can start during the read, after admission. Its settlement
// cannot restart a failed submission or grant ownership of that run.
func TestPiNextRefusesRunStartingBeforeWrite(t *testing.T) {
	e, h := warmRefreshFixture(t)
	e.noise(t, "run")
	op := e.requireWriterBusy(t, h)
	e.control(t, e.piControlRef(t), `{"type":"agent_settled"}`, `{"type":"fixture_marker","name":"unrelated run settled"}`)
	e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && s.Meta.NativeName == "unrelated run settled"
	})
	require.That(t, e.submitNext(h, "next", "second") == op, "unrelated settlement changed receipt")
	e.submitCompleted(t, h, e.pi, "fresh", "second")
	e.requirePiDelivery(t, []string{"first", "second"})
}

func TestPiNextFailedPreflightSurvivesWriterExit(t *testing.T) {
	e, h := warmRefreshFixture(t)
	e.noise(t, "always")
	op := e.requireWriterBusy(t, h)
	e.control(t, e.piControlRef(t), `{"type":"fixture_exit"}`)
	e.w.until(h, 5*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseFailed })
	e.noise(t, "0")
	require.That(t, e.submitNext(h, "next", "second") == op && starts(t, e.root) == 1, "replay reopened writer")
	e.requirePiInputs(t, "first")
	e.submitCompleted(t, h, e.pi, "fresh", "second")
	require.That(t, starts(t, e.root) == 2 && e.op("next") == op, "wrong writer count or prior receipt")
	e.requirePiDelivery(t, []string{"first", "second"})
}
