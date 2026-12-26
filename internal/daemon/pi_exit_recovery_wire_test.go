//go:build linux

package daemon_test

import (
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiExitRecoveryAccepted(t *testing.T) {
	t.Parallel()
	p := piScenarioFixture(t, "NewSend", 0)
	p.turn("warm", "warm")
	p.hold()
	p.emit(`{"type":"fixture_exit"}`)

	// Observe the transient receipt on the subscription: a fast idle proof
	// could already have replaced it by the time operations.get runs.
	for {
		op := readWireEvent[proto.OperationStatus](p.observer, proto.EventSessionOperationChanged)
		if op.OperationID == "run" && op.Reason == "terminal_unknown" {
			require.That(t, op.State == "accepted", op)
			break
		}
	}
	p.requirePiInputs(t, "warm", "/controller-hold")
	// Cleanup alone must settle the held user entry, without a submit or resume.
	op := p.awaitOp("run", "failed")
	require.That(t, op.Reason == "interrupted", op)
	require.That(t, p.w.snapshot(p.h).Meta.Phase == proto.PhaseFailed, "writer exit was not reported")
	p.requirePiInputs(t, "warm", "/controller-hold")
	p.submitCompleted(t, p.h, p.pi, "fresh", "fresh")
	p.requirePiInputs(t, "warm", "/controller-hold", "fresh")
}

func TestPiExitRecoveryUnknown(t *testing.T) {
	t.Parallel()
	p := piScenarioFixture(t, "NewSend", 0)
	p.turn("warm", "warm")
	op, err := p.submit("tail", "next", "/crash-fixture")
	require.That(t, err == nil && op.State == "unknown", err, op)

	// Once cleanup finishes, only the unresolved receipt should block a write.
	s := p.w.until(p.h, 5*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseFailed })
	require.That(t, !slices.Contains(s.Meta.Intents, "next"), s.Meta)
	_, err = p.submit("blocked", "next", "blocked")
	require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "reconciliation_required", err)
	p.requirePiInputs(t, "warm", "/crash-fixture")

	ack := callResult[proto.OperationStatus](p.w, proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "tail"})
	require.That(t, ack.State == "acknowledged", ack)
	waitFor(t, 5*time.Second, "idle proof restores next after acknowledgement", func() bool {
		return slices.Contains(p.w.snapshot(p.h).Meta.Intents, "next")
	})
	p.requirePiInputs(t, "warm", "/crash-fixture")
	p.submitCompleted(t, p.h, p.pi, "fresh", "fresh")
	p.requirePiInputs(t, "warm", "/crash-fixture", "fresh")
}
