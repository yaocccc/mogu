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
)

func TestControllerCloseAndTargetedAbort(t *testing.T) {
	e, m := controllerPi(t)
	h := m.Session
	v := m.SelectionVersion
	e.submit(h, e.pi, "cmd", "/fixture-handled", v, "completed")
	epoch := e.w.snapshot(h).Meta.BindingEpoch
	gate := filepath.Join(e.root, "hold-controller-idle")
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	er := e.w.wait(e.w.send(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}), nil)
	if er == nil || er.Code != proto.CodeBusy {
		t.Fatal(er)
	}
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}, nil)
	e.submit(h, e.pi, "run1", "/controller-hold", v, "accepted")
	pid, _ := e.piCalls(t)
	ref := proto.SessionInfo{NativeID: strconv.Itoa(pid)}
	m = e.w.snapshot(h).Meta
	if m.BindingEpoch == epoch || !slices.Contains(m.Intents, "steer") || !slices.Contains(m.Intents, "followUp") {
		t.Fatal(m)
	}
	check := func(method string, v any, reason string) {
		t.Helper()
		er := e.w.wait(e.w.send(method, v), nil)
		if er == nil || er.Code != proto.CodeUnavailable || er.Reason != reason || e.w.snapshot(h).Meta.QueuePaused {
			t.Fatal(reason, er)
		}
	}
	check(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &epoch}, "stale_binding")
	check(proto.MethodSessionClose, proto.SessionCloseParams{Session: h, Force: true, BindingEpoch: &epoch}, "stale_binding")
	e.control(t, ref, `{"type":"agent_settled"}`)
	e.await(t, "run1", "completed")
	e.submit(h, e.pi, "run2", "/controller-hold", v, "accepted")
	check(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &m.BindingEpoch, Operation: "run1"}, "stale_operation")
	e.control(t, ref, `{"type":"agent_settled","aborted":true}`)
	e.await(t, "run2", "failed")
	e.w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: h}, nil)
	waitFor(t, 4*time.Second, "reclaim paused idle writer", func() bool {
		var live proto.SessionsLive
		e.w.call(proto.MethodSessionsLive, nil, &live)
		return !slices.ContainsFunc(live.Sessions, func(s proto.SessionInfo) bool { return s.Session == h })
	})
}
func TestCompactionEndPumpsNext(t *testing.T) {
	e := queueEdgeFixture(t)
	m := openEdgePi(e)
	e.submit(m.Session, e.pi, "warm", "warm", m.SelectionVersion, "accepted")
	e.await(t, "warm", "completed")
	pid, _ := e.piCalls(t)
	ref := proto.SessionInfo{NativeID: strconv.Itoa(pid)}
	e.control(t, ref, `{"type":"compaction_start"}`)
	e.w.until(m.Session, time.Second, func(s proto.Snapshot) bool { return s.Meta.Compacting })
	e.submit(m.Session, e.pi, "next", "queued", m.SelectionVersion, "queued")
	e.control(t, ref, `{"type":"compaction_end"}`)
	e.await(t, "next", "completed")
}
func TestHandoffAdmission(t *testing.T) {
	e := queueEdgeFixture(t)
	m := openEdgePi(e)
	h := m.Session
	e.submit(h, e.pi, "warm", "warm", m.SelectionVersion, "accepted")
	e.await(t, "warm", "completed")
	wait, allow := make(chan struct{}), make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(allow)
		}
	}()
	daemon.InstallCrashBarrier(e.s, func(stage string) {
		if stage == "ack_before_commit" {
			select {
			case <-wait:
				return
			default:
				close(wait)
			}
			<-allow
		}
	})
	v := e.pick(h, e.cx, m.SelectionVersion)
	j := e.w.send(proto.MethodSessionSubmit, proto.SubmitParams{Session: h, Intent: "next", RouteID: e.cx, OperationID: "transfer", Text: "change", ExpectedSelectionVersion: &v})
	select {
	case <-wait:
	case <-time.After(4 * time.Second):
		t.Fatal("handoff not reached")
	}
	if m = e.w.snapshot(h).Meta; m.SwitchState != "transferring" || !slices.Equal(m.Intents, []string{"next"}) {
		t.Fatal(m)
	}
	v = e.pick(h, e.cx, v)
	for _, intent := range []string{"steer", "followUp"} {
		er := e.w.wait(e.w.send(proto.MethodSessionSubmit, proto.SubmitParams{Session: h, Intent: intent, RouteID: e.cx, OperationID: intent, Text: "no", ExpectedSelectionVersion: &v}), nil)
		if er == nil || er.Code != proto.CodeUnavailable {
			t.Fatal(intent, er)
		}
	}
	e.submit(h, e.cx, "queued", "dependent", v, "queued")
	close(allow)
	released = true
	if er := e.w.wait(j, nil); er != nil {
		t.Fatal(er)
	}
	e.await(t, "transfer", "completed")
	e.await(t, "queued", "completed")
}
