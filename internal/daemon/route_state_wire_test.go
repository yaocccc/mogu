//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestControllerCloseAndTargetedAbort(t *testing.T) {
	t.Parallel()
	e, m := controllerPiWithIdle(t, 150*time.Millisecond)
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
		require.That(t, er != nil && er.Code == proto.CodeUnavailable && er.Reason == reason && !e.w.snapshot(h).Meta.QueuePaused, reason, er)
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
	waitFor(t, 4*time.Second, "reclaim paused idle writer", func() bool {
		live := callResult[proto.SessionsLive](e.w, proto.MethodSessionsLive, nil)
		return !slices.ContainsFunc(live.Sessions, func(s proto.SessionInfo) bool { return s.Session == h })
	})
}
func TestControllerPiAbortMissingAck(t *testing.T) {
	t.Parallel()
	e, m := controllerPiWithConfig(t, func(c *daemon.Config) {
		withFixtureEnv(t, c, map[string]string{"MOGU_TEST_ABORT_BARRIER": "1"})
		daemon.SetRouteControlTimeout(c, 150*time.Millisecond)
	})
	h := m.Session
	e.submit(h, e.pi, "run", "/controller-hold", "accepted")
	e.submit(h, e.pi, "later", "after", "queued")
	require.NoError(t, os.WriteFile(filepath.Join(e.root, "allow-abort-idle"), nil, 0600))
	epoch := e.w.snapshot(h).Meta.BindingEpoch
	abort := e.w.send(proto.MethodSessionAbort, proto.SessionRef{Session: h, Operation: "run", BindingEpoch: &epoch})
	e.await(t, "run", "failed") // Pi settled and proved idle, but never replies to abort.
	require.That(t, e.w.wait(abort, nil) != nil, "missing abort ACK reported as success")
	meta := e.w.snapshot(h).Meta
	require.That(t, meta.QueuePaused && !meta.Busy && e.op("later").State == "queued", meta)
	e.w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: h}, nil)
	e.await(t, "later", "completed")
	e.requirePiInputs(t, "/controller-hold", "after")
}

func TestCompactionEndPumpsNext(t *testing.T) {
	t.Parallel()
	e := piEdgeFixture(t)
	m := e.warmPi(t, "warm", "warm")
	pid, _ := e.piCalls(t)
	ref := proto.SessionInfo{NativeID: strconv.Itoa(pid)}
	e.control(t, ref, `{"type":"compaction_start"}`)
	e.w.until(m.Session, time.Second, func(s proto.Snapshot) bool { return s.Meta.Compacting })
	e.submit(m.Session, e.pi, "next", "queued", "queued")
	e.control(t, ref, `{"type":"compaction_end"}`)
	e.await(t, "next", "completed")
}
