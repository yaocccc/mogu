//go:build linux

package daemon_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func waitChildIdle(t *testing.T, w *wire, child, logicalID string) {
	t.Helper()
	waitFor(t, 3*time.Second, "idle child snapshot and live row", func() bool {
		m := w.snapshot(child).Meta
		if m.Busy || m.Working.Active || m.Status != proto.StatusIdle || len(m.PendingOperations) != 0 {
			return false
		}
		return slices.ContainsFunc(liveList(w), func(row proto.SessionInfo) bool {
			return row.Session == child && row.LogicalID == logicalID && row.Status == proto.StatusIdle
		})
	})
}

func heldPiChild(t *testing.T) (delegateControl, proto.OperationStatus, string) {
	t.Helper()
	e := newDelegateControl(t, false)
	op := e.publishedWorker(t, map[string]string{"profile": "worker", "title": "Worker", "prompt": "/fixture-hold"})
	child := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: op.LogicalID}).Session.Session
	e.await(t, op.OperationID, "accepted")
	return e, op, child
}

func requireInterruptionReport(t *testing.T, e delegateControl, op proto.OperationStatus, steers []string) {
	t.Helper()
	// Check the exact report (no draft text), input order and delivery count
	// before a new dispatch can supersede the interruption.
	report := fmt.Sprintf("[Subagent %s · operation %s · failed]\ninterrupted", op.LogicalID, op.OperationID)
	want := append(append([]string{"/fixture-hold", "/fixture-hold"}, steers...), report)
	waitFor(t, 5*time.Second, "interruption report", func() bool {
		return commands(t, e.root, "prompt") >= len(want)
	})
	var streaming []int
	for i := 2; i < len(want); i++ {
		streaming = append(streaming, i)
	}
	e.requirePiDelivery(t, want, streaming...)
}

func TestDelegateInterruptPendingSteer(t *testing.T) {
	for _, mode := range []string{"single", "multiple", "streaming"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("MOGU_TEST_STEER", mode)
			e, op, child := heldPiChild(t)
			sent := []string{pendingText}
			if mode == "multiple" {
				sent = append(sent, pendingText+" second")
			}
			var receipts []proto.OperationStatus
			for _, text := range sent {
				steer := e.dispatch(t, "send_message", map[string]string{"to": op.LogicalID, "message": text})
				require.That(t, steer.State == "completed" && steer.OperationID != op.OperationID, steer)
				receipts = append(receipts, e.op(steer.OperationID))
			}

			res := e.tool(t, "interrupt_subagent", map[string]string{"logicalId": op.LogicalID, "operationId": op.OperationID}, false)
			for _, text := range sent {
				require.That(t, !strings.Contains(stringify(res.Content), text), res.Content)
			}

			stopped := e.await(t, op.OperationID, "failed")
			require.That(t, stopped.Reason == "interrupted", stopped)
			waitChildIdle(t, e.w, child, op.LogicalID)
			requireAbortTrace(t, e.root, clearTrace)
			for _, receipt := range receipts {
				require.That(t, e.op(receipt.OperationID) == receipt, "changed steer receipt")
			}
			var list toolList
			listed := e.tool(t, "list_subagents", map[string]string{"logicalId": op.LogicalID}, false)
			require.NoError(t, json.Unmarshal([]byte(stringify(listed.StructuredContent)), &list))
			require.That(t, len(list.Subagents) == 1, list)
			row := list.Subagents[0]
			require.That(t, !row.Pending && row.Status == string(proto.StatusIdle) && row.LastDispatch.OperationID == op.OperationID &&
				row.LastDispatch.State == "failed" && row.LastDispatch.Reason == "interrupted", row)
			requireInterruptionReport(t, e, op, sent)

			// Child remains usable after parent interrupt converges.
			next := e.dispatch(t, "send_message", map[string]string{"to": op.LogicalID, "message": "after interrupt"})
			require.That(t, next.OperationID != op.OperationID, next)
			e.await(t, next.OperationID, "completed")
			waitChildIdle(t, e.w, child, op.LogicalID)
		})
	}
}

func TestDelegateDirectManualAbortKeepsDraftRecovery(t *testing.T) {
	e, op, child := heldPiChild(t)

	steer := e.dispatch(t, "send_message", map[string]string{"to": op.LogicalID, "message": pendingText})
	require.That(t, steer.State == "completed", steer)

	meta := e.w.snapshot(child).Meta
	require.That(t, meta.BindingEpoch != 0 && meta.Busy, meta)
	result := callResult[proto.SessionAbortResult](e.w, proto.MethodSessionAbort, proto.SessionRef{
		Session:      child,
		BindingEpoch: &meta.BindingEpoch,
		Operation:    op.OperationID,
	})
	require.That(t, result.Draft == pendingText, result)
	stopped := e.await(t, op.OperationID, "failed")
	require.That(t, stopped.Reason == "interrupted", stopped)
	waitChildIdle(t, e.w, child, op.LogicalID)
	requireAbortTrace(t, e.root, clearTrace)
}

func TestDelegateInterruptPreservesUserAndMixedSteers(t *testing.T) {
	const (
		parentSteerText = pendingText + " parent-note"
		userSteerText   = pendingText + " user-secret-draft"
	)
	for _, tc := range []struct {
		name      string
		order     []string // "parent", "user"
		wantDraft string
	}{
		{"user-only", []string{"user"}, userSteerText},
		{"parent-then-user", []string{"parent", "user"}, parentSteerText + "\n\n" + userSteerText},
		{"user-then-parent", []string{"user", "parent"}, userSteerText + "\n\n" + parentSteerText},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, op, child := heldPiChild(t)

			for _, who := range tc.order {
				if who == "parent" {
					steer := e.dispatch(t, "send_message", map[string]string{"to": op.LogicalID, "message": parentSteerText})
					require.That(t, steer.State == "completed", steer)
				} else {
					steer := e.submitNext(child, "user-steer", userSteerText)
					require.That(t, steer.State == "completed" && steer.OperationID == "user-steer", steer)
				}
			}

			meta := e.w.snapshot(child).Meta
			require.That(t, meta.BindingEpoch != 0 && meta.Busy, meta)

			// Parent interrupt aborts the active run, but must refuse to clear
			// user/mixed pending input and must never leak queued text to parent.
			res := e.tool(t, "interrupt_subagent", map[string]string{"logicalId": op.LogicalID, "operationId": op.OperationID}, true)
			msg := stringify(res.Content)
			require.That(t, strings.Contains(msg, "writer_busy") &&
				!strings.Contains(msg, userSteerText) &&
				!strings.Contains(msg, parentSteerText), msg)
			requireAbortTrace(t, e.root, "abort abort-ack")
			require.That(t, commands(t, e.root, "clear_queue") == 0, "parent cleared user pending input")
			require.That(t, e.op(op.OperationID).State == "accepted", e.op(op.OperationID))

			// Repeating parent interrupt still refuses without duplicating abort or clearing.
			res2 := e.tool(t, "interrupt_subagent", map[string]string{"logicalId": op.LogicalID, "operationId": op.OperationID}, true)
			require.That(t, strings.Contains(stringify(res2.Content), "writer_busy"), res2.Content)
			require.That(t, commands(t, e.root, "abort") == 1 && commands(t, e.root, "clear_queue") == 0, "unexpected duplicate abort or clear")

			// Guard checks remain strict during pending recovery.
			wrongEpoch := meta.BindingEpoch + 1
			err := e.w.wait(e.w.send(proto.MethodSessionAbort, proto.SessionRef{
				Session: child, BindingEpoch: &wrongEpoch, Operation: op.OperationID,
			}), nil)
			require.That(t, err != nil && err.Reason == "stale_binding", err)
			err = e.w.wait(e.w.send(proto.MethodSessionAbort, proto.SessionRef{
				Session: child, BindingEpoch: &meta.BindingEpoch, Operation: "wrong-op",
			}), nil)
			require.That(t, err != nil && err.Reason == "stale_operation", err)
			e.tool(t, "interrupt_subagent", map[string]string{"logicalId": op.LogicalID, "operationId": "wrong-op"}, true)
			require.That(t, commands(t, e.root, "abort") == 1 && commands(t, e.root, "clear_queue") == 0)

			// User can safely recover via manual session.abort with the same
			// bindingEpoch and operationId, without a duplicate native abort.
			got := callResult[proto.SessionAbortResult](e.w, proto.MethodSessionAbort, proto.SessionRef{
				Session:      child,
				BindingEpoch: &meta.BindingEpoch,
				Operation:    op.OperationID,
			})
			require.That(t, got.Draft == tc.wantDraft, got.Draft, tc.wantDraft)
			stopped := e.await(t, op.OperationID, "failed")
			require.That(t, stopped.Reason == "interrupted", stopped)
			waitChildIdle(t, e.w, child, op.LogicalID)
			requireAbortTrace(t, e.root, clearTrace)

			// A repeated manual abort after recovery must report stale_operation and not clear again.
			err = e.w.wait(e.w.send(proto.MethodSessionAbort, proto.SessionRef{
				Session: child, BindingEpoch: &meta.BindingEpoch, Operation: op.OperationID,
			}), nil)
			require.That(t, err != nil && err.Reason == "stale_operation", err)
			require.That(t, commands(t, e.root, "abort") == 1 && commands(t, e.root, "clear_queue") == 1)

			requireInterruptionReport(t, e, op, strings.Split(tc.wantDraft, "\n\n"))

			// Child can continue to be used after recovery.
			e.submitCompleted(t, child, e.pi, "after-recover", "after recover")
			waitChildIdle(t, e.w, child, op.LogicalID)
		})
	}
}

func TestDelegateInterruptRefusesUnidentifiablePendingInput(t *testing.T) {
	for _, mode := range []string{"follow-up", "unattributed-slot", "replace-before-ack", "replace-after-ack"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("MOGU_TEST_STEER", mode)
			e, op, child := heldPiChild(t)

			steer := e.dispatch(t, "send_message", map[string]string{"to": op.LogicalID, "message": pendingText})
			require.That(t, steer.State == "completed", steer)

			want := pendingText
			switch mode {
			case "follow-up":
				e.control(t, e.piControlRef(t), `{"type":"queue_update","steering":["`+pendingText+`"],"followUp":["external follow-up"]}`)
			case "unattributed-slot":
				e.control(t, e.piControlRef(t), `{"type":"auto_retry_start"}`)
			default:
				want = "external steer"
			}
			e.control(t, e.piControlRef(t), `{"type":"fixture_marker","name":"queue seen"}`)
			meta := e.w.until(child, 3*time.Second, func(s proto.Snapshot) bool {
				return s.Meta.NativeName == "queue seen"
			}).Meta

			res := e.tool(t, "interrupt_subagent", map[string]string{"logicalId": op.LogicalID, "operationId": op.OperationID}, true)
			require.That(t, strings.Contains(stringify(res.Content), "writer_busy") && !strings.Contains(stringify(res.Content), pendingText), res.Content)
			requireAbortTrace(t, e.root, "abort abort-ack")
			require.That(t, commands(t, e.root, "clear_queue") == 0)

			// User still has a safe manual recovery path with the same epoch and operation.
			got := callResult[proto.SessionAbortResult](e.w, proto.MethodSessionAbort, proto.SessionRef{
				Session:      child,
				BindingEpoch: &meta.BindingEpoch,
				Operation:    op.OperationID,
			})
			require.That(t, got.Draft == want, got)
			stopped := e.await(t, op.OperationID, "failed")
			require.That(t, stopped.Reason == "interrupted", stopped)
			waitChildIdle(t, e.w, child, op.LogicalID)
			requireAbortTrace(t, e.root, clearTrace)
		})
	}
}

func TestDelegateInterruptRetryAfterRejectedClear(t *testing.T) {
	e, op, child := heldPiChild(t)

	steer := e.dispatch(t, "send_message", map[string]string{"to": op.LogicalID, "message": pendingText})
	require.That(t, steer.State == "completed", steer)

	gate := filepath.Join(e.root, "reject-clear")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	e.tool(t, "interrupt_subagent", map[string]string{"logicalId": op.LogicalID, "operationId": op.OperationID}, true)
	requireAbortTrace(t, e.root, "abort abort-ack clear_queue")
	require.That(t, e.op(op.OperationID).State == "accepted")

	// Once clear_queue succeeds, retrying interrupt_subagent converges without a second abort.
	require.NoError(t, os.Remove(gate))
	e.tool(t, "interrupt_subagent", map[string]string{"logicalId": op.LogicalID, "operationId": op.OperationID}, false)
	stopped := e.await(t, op.OperationID, "failed")
	require.That(t, stopped.Reason == "interrupted", stopped)
	waitChildIdle(t, e.w, child, op.LogicalID)
	requireAbortTrace(t, e.root, "abort abort-ack clear_queue clear_queue clear_queue-ack")
}

func TestDelegateInterruptRecoveryRequiresMatchingEnd(t *testing.T) {
	for _, state := range []string{"running", "unknown-outcome", "new-run"} {
		t.Run(state, func(t *testing.T) {
			e, op, child := heldPiChild(t)
			steer := e.submitNext(child, "user-steer", pendingText)
			require.That(t, steer.State == "completed", steer)
			m := e.w.snapshot(child).Meta
			stop := proto.SessionRef{Session: child, BindingEpoch: &m.BindingEpoch, Operation: op.OperationID}

			gate := filepath.Join(e.root, "abort-ack-only")
			require.NoError(t, os.WriteFile(gate, nil, 0600))
			e.tool(t, "interrupt_subagent", map[string]string{"logicalId": op.LogicalID, "operationId": op.OperationID}, true)
			requireAbortTrace(t, e.root, "abort abort-ack")
			require.NoError(t, os.Remove(gate))

			if state == "running" {
				requireSubmitBusy(e.w, localInput(m, e.pi, "late", "do not steer after abort ACK"))
			} else {
				events := []string{`{"type":"agent_settled"}`}
				if state == "new-run" {
					events = append(events, `{"type":"agent_start"}`, `{"type":"agent_settled"}`)
				}
				e.control(t, e.piControlRef(t), append(events, `{"type":"fixture_marker","name":"end observed"}`)...)
				e.w.until(child, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.NativeName == "end observed" })
			}
			var result proto.SessionAbortResult
			err := e.w.wait(e.w.send(proto.MethodSessionAbort, stop), &result)
			if state == "new-run" {
				require.That(t, err != nil && err.Reason == "stale_operation" && result.Draft == "", err, result)
				requireAbortTrace(t, e.root, "abort abort-ack")
				return
			}
			require.That(t, err == nil && result.Draft == pendingText, err, result)
			if state == "running" {
				requireAbortTrace(t, e.root, "abort abort-ack "+clearTrace)
				require.That(t, e.await(t, op.OperationID, "failed").Reason == "interrupted")
			} else {
				requireAbortTrace(t, e.root, clearTrace)
				waitFor(t, 3*time.Second, "unknown turn outcome", func() bool {
					got := e.op(op.OperationID)
					return got.State == "accepted" && got.Reason == "terminal_unknown"
				})
			}
			require.That(t, e.op(steer.OperationID) == steer)
		})
	}
}
