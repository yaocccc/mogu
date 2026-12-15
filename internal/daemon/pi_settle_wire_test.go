package daemon_test

import (
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func openEdgePi(e edgeFixture) proto.SessionMeta {
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{Cwd: e.root, RouteID: e.pi, CreationID: "pi-create"})
	return e.w.snapshot(o.Session.Session).Meta
}

// warmPi completes the first turn and returns the original selection.
func (e edgeFixture) warmPi(t *testing.T, id, text string) proto.SessionMeta {
	t.Helper()
	m := openEdgePi(e)
	e.submit(m.Session, e.pi, id, text, m.SelectionVersion, "accepted")
	e.await(t, id, "completed")
	return m
}

func TestRoutedPiHandledPromptCompletes(t *testing.T) {
	e := queueEdgeFixture(t)
	h := openEdgePi(e)
	v := h.SelectionVersion
	for _, x := range []struct{ id, text string }{{"extension", "/fixture-handled"}, {"normal", "plain"}} {
		e.submit(h.Session, e.pi, x.id, x.text, v, "accepted")
		e.await(t, x.id, "completed")
	}
	if m := e.w.snapshot(h.Session).Meta; m.Busy || m.QueuePaused || len(m.PendingOperations) != 0 {
		t.Fatal(m)
	}
}

func TestRoutedPiStartedAckOrdering(t *testing.T) {
	for _, bridge := range []string{"", "worker"} {
		t.Run("bridge_"+bridge, func(t *testing.T) { t.Setenv("MOGU_TEST_BRIDGE", bridge); testPiStartedAckOrdering(t) })
	}
}
func testPiStartedAckOrdering(t *testing.T) {
	t.Setenv("MOGU_TEST_PI_ACK", "started")
	e := queueEdgeFixture(t)
	h := openEdgePi(e)
	v := h.SelectionVersion
	for _, intent := range []string{"next", "steer", "followUp"} {
		op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: h.Session, RouteID: e.pi, OperationID: intent, ExpectedSelectionVersion: &v, Text: intent, Intent: intent})
		require.That(t, op.State == "accepted", op)
	}
	for _, id := range []string{"next", "steer", "followUp"} {
		e.await(t, id, "completed")
	}
	e.submit(h.Session, e.pi, "again", "again", v, "accepted")
	e.await(t, "again", "completed")
	seen := map[string]bool{}
	for _, row := range edgeRows(t, filepath.Join(e.root, "wire.jsonl")) {
		cmd, ok := row["command"].(map[string]any)
		if !ok || cmd["type"] != "prompt" {
			continue
		}
		message, _ := cmd["message"].(string)
		behavior, present := cmd["streamingBehavior"]
		switch message {
		case "next", "again":
			require.That(t, !present, message, behavior)
		case "steer", "followUp":
			require.That(t, behavior == message, message, behavior)
		default:
			continue
		}
		seen[message] = true
	}
	require.That(t, len(seen) == 4, seen)
	if m := e.w.snapshot(h.Session).Meta; len(m.PendingOperations) != 0 {
		t.Fatal(m)
	}
}
