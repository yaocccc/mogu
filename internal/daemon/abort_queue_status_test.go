//go:build linux

package daemon_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func waitIdleAfterAbort(t *testing.T, w *wire, h string) {
	t.Helper()
	waitFor(t, 3*time.Second, "idle snapshot and live row after abort", func() bool {
		m := w.snapshot(h).Meta
		if m.Busy || m.Working.Active || m.Status != proto.StatusIdle || len(m.PendingOperations) != 0 {
			return false
		}
		rows := liveList(w)
		return len(rows) == 1 && rows[0].Session == h && rows[0].Status == proto.StatusIdle
	})
}

// Compare requests and successful replies in wire order, including retries.
func requireAbortTrace(t *testing.T, root, want string) {
	t.Helper()
	// The fake flushes the reply before appending it to its wire log.
	var trace []string
	n := len(strings.Fields(want))
	waitFor(t, 3*time.Second, "abort trace: "+want, func() bool {
		trace = abortTrace(t, root)
		return len(trace) >= n
	})
	require.That(t, strings.Join(trace, " ") == want, trace, want)
}

func abortTrace(t *testing.T, root string) []string {
	t.Helper()
	var trace []string
	for _, row := range edgeRows(t, filepath.Join(root, "wire.jsonl")) {
		cmd, _ := row["command"].(map[string]any)
		if typ, _ := cmd["type"].(string); typ == "abort" || typ == "clear_queue" {
			trace = append(trace, typ)
		}
		ev, _ := row["event"].(map[string]any)
		if typ, _ := ev["command"].(string); ev["type"] == "response" && ev["success"] == true && (typ == "abort" || typ == "clear_queue") {
			trace = append(trace, typ+"-ack")
		}
	}
	return trace
}

func TestAbortDirectDeliveryStatus(t *testing.T) {
	e := queueEdgeFixture(t)
	h := openEdgePi(e).Session
	e.submit(h, e.pi, "run", "/fixture-hold", "accepted")
	// Identical text under different IDs is two deliveries; replay is not a third.
	first := e.submitNext(h, "first", "same text")
	second := e.submitNext(h, "second", "same text")
	require.That(t, first.State == "completed" && second.State == "completed" &&
		first.OperationID == "first" && second.OperationID == "second", first, second)
	require.That(t, e.submitNext(h, "first", "same text") == first, "lost first delivery receipt")
	m := e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && s.Meta.Working.Active && len(s.Meta.PendingOperations) == 1
	}).Meta
	require.That(t, m.BindingEpoch != 0 && m.PendingOperations[0] == e.op("run"), m)
	e.requirePiDelivery(t, []string{"/fixture-hold", "same text", "same text"}, 1, 2)
	var result proto.SessionAbortResult
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h, BindingEpoch: &m.BindingEpoch}, &result)
	require.That(t, result.Draft == "" && commands(t, e.root, "clear_queue") == 0, result)
	run := e.await(t, "run", "failed")
	require.That(t, run.Reason == "interrupted", run)
	waitIdleAfterAbort(t, e.w, h)
	e.submitCompleted(t, h, e.pi, "later", "later")
	require.That(t, e.op("run") == run && e.op("first") == first && e.op("second") == second, "fresh turn changed old receipts")
	require.That(t, commands(t, e.root, "abort") == 1, "unexpected abort count")
	e.requirePiDelivery(t, []string{"/fixture-hold", "same text", "same text", "later"}, 1, 2)
}

const (
	pendingText = "/fixture-pending-steer"
	clearTrace  = "abort abort-ack clear_queue clear_queue-ack"
)

func pendingSteer(t *testing.T) (edgeFixture, proto.SessionMeta, proto.SessionRef, proto.OperationStatus) {
	t.Helper()
	e := piEdgeFixture(t)
	h := openEdgePi(e).Session
	e.submit(h, e.pi, "run", "/fixture-hold", "accepted")
	steer := e.submitNext(h, "steer", pendingText)
	require.That(t, steer.State == "completed" && steer.OperationID == "steer", steer)
	m := e.activePiMeta(h)
	require.That(t, m.PendingOperations[0] == e.op("run"), m)
	return e, m, proto.SessionRef{Session: h, BindingEpoch: &m.BindingEpoch, Operation: "run"}, steer
}

func TestAbortPendingSteerClearsQueue(t *testing.T) {
	for _, mode := range []string{"normal", "reject-abort", "reject-state-after-clear"} {
		t.Run(mode, func(t *testing.T) {
			e, m, ref, steer := pendingSteer(t)
			h := ref.Session
			require.That(t, e.submitNext(h, "steer", pendingText) == steer, "lost steer receipt")
			e.requirePiDelivery(t, []string{"/fixture-hold", pendingText}, 1)
			want := clearTrace
			gate := filepath.Join(e.root, mode)
			if mode != "normal" {
				require.NoError(t, os.WriteFile(gate, nil, 0600))
			}
			if mode == "reject-abort" {
				e.w.fails(proto.CodeBackend, proto.MethodSessionAbort, ref)
				requireAbortTrace(t, e.root, "abort")
				require.That(t, e.op("run").State == "accepted" && e.op("steer") == steer, "rejected abort changed receipts")
				require.NoError(t, os.Remove(gate))
				want = "abort " + want
			}

			result := callResult[proto.SessionAbortResult](e.w, proto.MethodSessionAbort, ref)
			require.That(t, result.Draft == pendingText, result)
			if mode == "reject-state-after-clear" {
				// The draft is already ours, but a fresh send still needs idle proof.
				requireSubmitBusy(e.w, localInput(m, e.pi, "during-settle", "must not send"))
				require.NoError(t, os.Remove(gate))
			}
			run := e.await(t, "run", "failed")
			require.That(t, run.Reason == "interrupted", run)
			waitIdleAfterAbort(t, e.w, h)
			require.That(t, e.op("steer") == steer && e.submitNext(h, "steer", pendingText) == steer, "abort changed steer receipt")

			e.submitCompleted(t, h, e.pi, "later", "later")
			waitIdleAfterAbort(t, e.w, h)
			require.That(t, e.op("run") == run && e.op("steer") == steer, "fresh turn changed old receipts")
			require.That(t, e.submitNext(h, "steer", pendingText) == steer, "replay changed steer receipt")
			require.That(t, starts(t, e.root) == 1, "unexpected Pi restart")
			e.requirePiDelivery(t, []string{"/fixture-hold", pendingText, "later"}, 1)
			requireAbortTrace(t, e.root, want)
		})
	}
}

func TestAbortPendingSteerWaitsForStoppedRun(t *testing.T) {
	for _, mode := range []string{"late-idle", "other-run"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("MOGU_TEST_ABORT_BARRIER", "1")
			e, m, ref, steer := pendingSteer(t)
			id := e.w.send(proto.MethodSessionAbort, ref)
			waitFixtureMarker(t, 3*time.Second, "settlement before ACK", e.root, "abort-idle-probed")
			allow := func(name string) {
				require.NoError(t, os.WriteFile(filepath.Join(e.root, name), nil, 0600))
			}
			var result proto.SessionAbortResult
			if mode == "other-run" {
				// Even a fully settled intervening run invalidates queue ownership.
				e.control(t, e.piControlRef(t), `{"type":"agent_start"}`, `{"type":"agent_settled"}`, `{"type":"fixture_marker","name":"other settled"}`)
				e.w.until(ref.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.NativeName == "other settled" })
				allow("allow-abort-idle")
				allow("allow-abort-ack")
				er := e.w.wait(id, &result)
				require.That(t, er != nil && er.Code == proto.CodeBusy && result.Draft == "", er, result)
				requireAbortTrace(t, e.root, "abort abort-ack")
			} else {
				allow("allow-abort-ack")
				waitFixtureMarker(t, 3*time.Second, "still streaming after ACK", e.root, "abort-probed-after-ack")
				requireAbortTrace(t, e.root, "abort abort-ack")
				requireSubmitBusy(e.w, localInput(m, e.pi, "during-stop", "must not send"))
				allow("allow-abort-idle")
				e.w.mustWait(id, &result)
				require.That(t, result.Draft == pendingText, result)
				waitIdleAfterAbort(t, e.w, ref.Session)
				requireAbortTrace(t, e.root, clearTrace)
			}
			require.That(t, e.op("steer") == steer, "changed steer receipt")
			e.requirePiDelivery(t, []string{"/fixture-hold", pendingText}, 1)
		})
	}
}

func TestAbortPendingSteerUnconfirmed(t *testing.T) {
	for _, tc := range []struct{ mode, trace string }{
		{"malformed-abort", "abort"},
		{"reject-clear", "abort abort-ack clear_queue"},
		{"malformed-clear", clearTrace},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			e, m, ref, steer := pendingSteer(t)
			require.NoError(t, os.WriteFile(filepath.Join(e.root, tc.mode), nil, 0600))
			e.w.fails(proto.CodeBackend, proto.MethodSessionAbort, ref)
			if tc.mode == "malformed-clear" {
				// The queue was drained but its contents are unconfirmed.
				waitIdleAfterAbort(t, e.w, ref.Session)
				require.That(t, e.op("run").Reason == "interrupted", e.op("run"))
			} else {
				requireSubmitBusy(e.w, localInput(m, e.pi, "later", "must not send"))
				require.That(t, e.w.snapshot(ref.Session).Meta.Busy && e.op("run").State == "accepted", e.op("run"))
			}
			requireAbortTrace(t, e.root, tc.trace)
			require.That(t, e.op("steer") == steer, "changed steer receipt")
			e.requirePiDelivery(t, []string{"/fixture-hold", pendingText}, 1)
		})
	}
}
