//go:build linux

package daemon_test

import (
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestLiveOnlySubmitAfterClose(t *testing.T) {
	e, m := controllerPi(t)
	e.submitCompleted(t, m.Session, e.pi, "warm", "warm", m.SelectionVersion)
	ready := e.w.snapshot(m.Session).Meta
	in := proto.SubmitParams{Session: m.Session, RouteID: ready.ActiveRoute, ExpectedSelectionVersion: &ready.SelectionVersion, OperationID: "live", Text: "do not wake", Intent: "next", LiveOnly: true}
	require.That(t, ready.Phase == proto.PhaseLive && ready.ActiveRoute == ready.SelectedRoute && ready.ActiveRoute == e.pi, ready)
	// Another client closes the writer after the caller prepared its input.
	other := recoveryPeer(t, e.fixture)
	other.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: m.Session}, nil)
	err := e.w.wait(e.w.send(proto.MethodSessionSubmit, in), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "binding_changed", err)
	require.That(t, starts(t, e.root) == 1, "cold submit started another writer")
	e.requirePiInputs(t, "warm")
	e.w.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: in.OperationID})
	cold := e.w.snapshot(m.Session).Meta
	require.That(t, cold.Phase == proto.PhaseCold && cold.SelectionVersion == ready.SelectionVersion && cold.SelectedRoute == e.pi, cold)
}

func TestLiveOnlySubmitAndReplay(t *testing.T) {
	e, m := controllerPi(t)
	e.submitCompleted(t, m.Session, e.pi, "warm", "warm", m.SelectionVersion)
	in := proto.SubmitParams{Session: m.Session, RouteID: e.pi, ExpectedSelectionVersion: &m.SelectionVersion, OperationID: "live", Text: "once", Intent: "next", LiveOnly: true}
	bad := in
	bad.Speed = "fast"
	e.w.fails(proto.CodeBadRequest, proto.MethodSessionSubmit, bad)
	bad.Speed, bad.LocalRoute = "", true
	e.w.fails(proto.CodeBadRequest, proto.MethodSessionSubmit, bad)
	op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, in)
	require.That(t, op.State == "accepted", op)
	e.await(t, in.OperationID, "completed")
	e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: m.Session}, nil)
	op = callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, in)
	require.That(t, op.State == "completed", op)
	require.That(t, starts(t, e.root) == 1 && commands(t, e.root, "get_commands") == 0, "unexpected writer or command lookup")
	e.requirePiInputs(t, "warm", "once")
}

func TestLiveOnlyQueuedSelectionChanged(t *testing.T) {
	e, m := controllerPi(t)
	e.submit(m.Session, e.pi, "run", "/controller-hold", m.SelectionVersion, "accepted")
	in := proto.SubmitParams{Session: m.Session, RouteID: e.pi, ExpectedSelectionVersion: &m.SelectionVersion, OperationID: "queued", Text: "stale", Intent: "next", LiveOnly: true}
	op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, in)
	require.That(t, op.State == "queued", op)
	v := e.pick(m.Session, e.cx, m.SelectionVersion)
	e.settle(t)
	e.await(t, "run", "completed")
	op = e.await(t, in.OperationID, "failed")
	require.That(t, op.Reason == "binding_changed", op)
	// The new selection is not the live route. It cannot authorize a handoff.
	in.OperationID, in.RouteID, in.ExpectedSelectionVersion = "transfer", e.cx, &v
	err := e.w.wait(e.w.send(proto.MethodSessionSubmit, in), nil)
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "binding_changed", err)
	meta := e.w.snapshot(m.Session).Meta
	require.That(t, meta.SelectedRoute == e.cx && meta.SelectionVersion == v && meta.ActiveRoute == e.pi, meta)
	require.That(t, starts(t, e.root) == 1 && e.cxCount(t, "create") == 0, "unexpected writer or handoff")
	e.requirePiInputs(t, "/controller-hold")
}

func TestLiveOnlyResumeAfterWriterExit(t *testing.T) {
	e, h, v := warmRefreshFixture(t)
	e.noise(t, "always") // Preflight queues the input before any native write.
	in := proto.SubmitParams{Session: h, RouteID: e.pi, ExpectedSelectionVersion: &v, OperationID: "live", Text: "do not resume", Intent: "next", LiveOnly: true}
	op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, in)
	require.That(t, op.State == "queued", op)
	e.control(t, e.piControlRef(t), `{"type":"fixture_exit"}`)
	e.w.until(h, 5*time.Second, func(s proto.Snapshot) bool { return s.Meta.QueuePaused })
	e.noise(t, "0")
	e.w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: h}, nil)
	op = e.await(t, in.OperationID, "failed")
	require.That(t, op.Reason == "binding_changed" && starts(t, e.root) == 1, op)
	e.requirePiInputs(t, "first")
}
