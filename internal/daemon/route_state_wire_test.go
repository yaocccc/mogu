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
	before := e.w.snapshot(h)
	e.submit(h, e.pi, "cmd", "/fixture-handled", "completed")
	after := e.w.snapshot(h)
	require.That(t, len(after.Items) == len(before.Items) && !after.Meta.Busy && len(after.Meta.PendingOperations) == 0, after.Meta)
	epoch := after.Meta.BindingEpoch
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
	for _, end := range []string{"compaction_end", "agent_settled", "native_compacting", "probe_event", "probe_timeout"} {
		t.Run(end, func(t *testing.T) {
			t.Setenv("MOGU_TEST_RPC_OVERRIDES", "1")
			e := piEdgeFixture(t)
			m := e.warmPi(t, "warm", "warm")
			ref := e.piControlRef(t)
			e.control(t, ref, `{"type":"compaction_start"}`)
			e.w.until(m.Session, time.Second, func(s proto.Snapshot) bool { return s.Meta.Compacting })
			requireSubmitBusy(e.w, localInput(m, e.pi, "next", "after compact"))
			e.requirePiInputs(t, "warm")
			if end == "native_compacting" {
				// Each stats step fences the pump's handling of one idle check.
				// Repeated unpaired ends must neither clear nor forget the block.
				e.overrideRPC(t, map[string]any{"state": map[string]bool{"isCompacting": true}, "stats_step": true})
				previous := 0
				for range 2 {
					e.control(t, ref, `{"type":"agent_settled"}`)
					meta := e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool {
						v := s.Meta.Stats.ContextTokens
						return v != nil && *v >= 10000 && *v > previous
					}).Meta
					previous = *meta.Stats.ContextTokens
					require.That(t, meta.Compacting && !meta.Busy, meta)
					requireSubmitBusy(e.w, localInput(m, e.pi, "next", "after compact"))
					e.requirePiInputs(t, "warm")
				}
				e.overrideRPC(t, map[string]any{})
				end = "agent_settled"
			}
			probe := end == "probe_event" || end == "probe_timeout"
			var statsBefore int
			if probe {
				statsBefore = commands(t, e.root, "get_session_stats")
				// Every state reply crosses a cosmetic event. In the timeout
				// case, drop replies until the first check has finished.
				e.overrideRPC(t, map[string]any{"stats_step": true, "state_status": true, "drop_state": end == "probe_timeout"})
				e.control(t, ref, `{"type":"agent_settled"}`)
				meta := e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool {
					v := s.Meta.Stats.ContextTokens
					return v != nil && *v >= 10000 && s.Meta.Statuses["state-reply"] != ""
				}).Meta
				if end == "probe_timeout" {
					require.That(t, meta.Compacting, "timeout granted idle")
					e.overrideRPC(t, map[string]any{"state_status": true})
				}
			} else {
				e.control(t, ref, `{"type":"`+end+`"}`)
			}
			e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Compacting })
			if probe {
				require.That(t, commands(t, e.root, "get_session_stats") == statsBefore+1, "expected one settlement stats refresh")
				e.overrideRPC(t, map[string]any{})
			}
			e.requirePiInputs(t, "warm")
			e.submitCompleted(t, m.Session, e.pi, "next", "after compact")
			e.requirePiDelivery(t, []string{"warm", "after compact"})
		})
	}
}
