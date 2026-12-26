//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestControllerCloseAndTargetedAbort(t *testing.T) {
	e, m := controllerPiWithIdle(t, time.Second)
	h := m.Session
	e.submit(h, e.pi, "cmd", "/fixture-handled", "completed")
	epoch := e.w.snapshot(h).Meta.BindingEpoch
	gate := filepath.Join(e.root, "hold-controller-idle")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	er := e.w.wait(e.w.send(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}), nil)
	require.That(t, er != nil && er.Code == proto.CodeBusy, er)
	require.NoError(t, os.Remove(gate))
	e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}, nil)
	e.submit(h, e.pi, "run1", "/controller-hold", "accepted")
	pid, _ := e.piCalls(t)
	ref := proto.SessionInfo{NativeID: strconv.Itoa(pid)}
	m = e.activePiMeta(h)
	require.That(t, m.BindingEpoch != epoch, m)
	check := func(method string, v any, reason string) {
		t.Helper()
		er := e.w.wait(e.w.send(method, v), nil)
		require.That(t, er != nil && er.Code == proto.CodeUnavailable && er.Reason == reason && e.w.snapshot(h).Meta.Busy && commands(t, e.root, "abort") == 0, reason, er)
	}
	check(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &epoch}, "stale_binding")
	check(proto.MethodSessionClose, proto.SessionCloseParams{Session: h, Force: true, BindingEpoch: &epoch}, "stale_binding")
	e.control(t, ref,
		`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"settled"}]}}`,
		`{"type":"agent_settled"}`)
	e.await(t, "run1", "completed")
	e.submit(h, e.pi, "run2", "/controller-hold", "accepted")
	check(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &m.BindingEpoch, Operation: "run1"}, "stale_operation")
	e.control(t, ref, `{"type":"agent_settled","aborted":true}`)
	e.await(t, "run2", "failed")
	e.w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: h}, nil)
	waitFor(t, 4*time.Second, "reclaim idle writer after interruption", func() bool {
		live := callResult[proto.SessionsLive](e.w, proto.MethodSessionsLive, nil)
		return !slices.ContainsFunc(live.Sessions, func(s proto.SessionInfo) bool { return s.Session == h })
	})
}
func TestControllerPiAbortMissingAck(t *testing.T) {
	t.Setenv("MOGU_TEST_ABORT_BARRIER", "1")
	e, m := controllerPi(t)
	h := m.Session
	e.submit(h, e.pi, "run", "/controller-hold", "accepted")
	require.NoError(t, os.WriteFile(filepath.Join(e.root, "allow-abort-idle"), nil, 0600))
	epoch := e.w.snapshot(h).Meta.BindingEpoch
	abort := e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: h, Operation: "run", BindingEpoch: &epoch})
	waitFixtureMarker(t, 3*time.Second, "idle check before abort ACK", e.root, "abort-idle-probed")
	requireSubmitBusy(e.w, localInput(m, e.pi, "later", "after"))
	run := e.await(t, "run", "failed") // Pi settled and proved idle, but never replies to abort.
	require.That(t, run.Reason == "interrupted" && commands(t, e.root, "abort") == 1, run)
	require.That(t, e.w.wait(abort, nil) != nil, "missing abort ACK reported as success")
	meta := e.w.snapshot(h).Meta
	require.That(t, !meta.Busy && len(meta.PendingOperations) == 0, meta)
	e.requirePiInputs(t, "/controller-hold")
	e.submitCompleted(t, h, e.pi, "later", "after")
	e.requirePiInputs(t, "/controller-hold", "after")
}

func TestCompactionRejectsDirectInput(t *testing.T) {
	e := queueEdgeFixture(t)
	m := e.warmPi(t, "warm", "warm")
	pid, _ := e.piCalls(t)
	ref := proto.SessionInfo{NativeID: strconv.Itoa(pid)}
	e.control(t, ref, `{"type":"compaction_start"}`)
	e.w.until(m.Session, time.Second, func(s proto.Snapshot) bool { return s.Meta.Compacting })
	requireSubmitBusy(e.w, localInput(m, e.pi, "next", "after compact"))
	e.requirePiInputs(t, "warm")
	e.control(t, ref, `{"type":"compaction_end"}`)
	e.w.until(m.Session, time.Second, func(s proto.Snapshot) bool { return !s.Meta.Compacting })
	e.submitCompleted(t, m.Session, e.pi, "next", "after compact")
	e.requirePiDelivery(t, []string{"warm", "after compact"})
}
