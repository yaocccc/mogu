//go:build linux

package daemon_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func discoveredCodex(t *testing.T, e edgeFixture) proto.SessionMeta {
	t.Helper()
	tid := "6bf12db3-dca2-480a-a746-d34276cb3fc2"
	writeJSON(t, filepath.Join(e.cxHome, "fixture-threads", tid+".json"), map[string]any{"id": tid, "sessionId": tid, "source": "cli", "status": map[string]any{"type": "idle"}, "historyMode": "legacy", "ephemeral": false, "createdAt": 1, "updatedAt": 1, "cwd": e.root, "modelProvider": "openai", "_model": "codex-fixture", "_archived": false, "turns": []any{map[string]any{"id": "old-turn", "status": "completed", "itemsView": "full", "items": []any{map[string]any{"id": "old-input", "type": "userMessage", "content": []any{map[string]string{"type": "text", "text": "CLI input"}}}}}}})
	e.w.call(proto.MethodSessionsList, proto.SessionsListParams{Refresh: true}, nil)
	var list proto.SessionsListResult
	waitFor(t, 5*time.Second, "discover cli thread", func() bool {
		e.w.call(proto.MethodSessionsList, proto.SessionsListParams{Cwd: e.root}, &list)
		return len(list.Sessions) > 0
	})
	opened := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: list.Sessions[0].LogicalID})
	snap := e.w.snapshot(opened.Session.Session)
	require.That(t, len(snap.Items) == 1 && snap.Items[0].Text == "CLI input", snap.Items)
	m := snap.Meta
	require.That(t, m.Phase == proto.PhaseCold && !m.ReadOnly, m)
	return m
}
func TestColdDiscoveredCodexSubmit(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	e.submit(m.Session, e.cx, "first", "from cli", "accepted")
	e.await(t, "first", "completed")
}

// A replayed reply is uncertain delivery. Exhausting local replay storage,
// in contrast, must reject before dispatch and leave a releasable writer.
func TestCodexReplayReceipts(t *testing.T) {
	t.Run("unmatched", func(t *testing.T) {
		e := queueEdgeFixture(t)
		m := discoveredCodex(t, e)
		cfg := filepath.Join(e.cxHome, "fixture.json")
		writeJSON(t, cfg, map[string]any{"startTurnId": "A", "beforeStartedIDs": []string{"X"}, "startAckAfterEnd": "inProgress"})
		// The receipt callback and terminal event take different paths to
		// the actor. Assert the committed result regardless of which wins.
		initial := e.local(localInput(m, e.cx, "original", "first"))
		require.That(t, (initial.State == "accepted" || initial.State == "completed") && initial.NativeReceipt == "A" && !initial.NotDelivered, initial)
		first := e.await(t, "original", "completed")
		require.That(t, first.NativeReceipt == "A" && !first.NotDelivered && e.cxCount(t, "turn/start") == 1, first)

		writeJSON(t, cfg, map[string]any{"replayCompletion": "X"})
		in := localInput(m, e.cx, "next", "second")
		got := e.local(in)
		require.That(t, got.State == "unknown" && !got.NotDelivered && got.NativeReceipt == "", got)
		require.That(t, e.op("original") == first && e.op(in.OperationID) == got && e.local(in) == got)
		blocked := e.local(localInput(m, e.cx, "blocked", "not yet safe"))
		require.That(t, blocked.State == "failed" && blocked.NotDelivered && blocked.NativeReceipt == "", blocked)
		require.That(t, e.op(in.OperationID) == got && e.cxCount(t, "turn/start") == 2, "unexpected resend after replay")
	})

	t.Run("full", func(t *testing.T) {
		e := queueEdgeFixture(t)
		m := discoveredCodex(t, e)
		writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"resumePriorCount": 65536})
		for _, id := range []string{"first", "second"} {
			in := localInput(m, e.cx, id, "no room for a receipt")
			got := e.local(in)
			require.That(t, got.State == "failed" && got.NotDelivered && got.NativeReceipt == "" && got.Reason == "not_accepted", got)
			require.That(t, e.op(id) == got && e.local(in) == got && e.cxCount(t, "turn/start") == 0)
		}
		require.That(t, !e.w.snapshot(m.Session).Meta.Busy)
		e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: m.Session}, nil)
		require.That(t, e.cxCount(t, "turn/start") == 0, "closing dispatched a turn")
	})
}

func TestCodexHeldTurnAfterEarlyApproval(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{
		"startTurnId": "A", "beforeStartedIDs": []string{"A"}, "approvalBeforeAck": true,
		"requests": []string{"command"}, "holdTurn": true,
	})
	in := localInput(m, e.cx, "held", "first")
	id := e.w.send(proto.MethodSessionSubmit, in)
	edgeAnswer(e.w, m.Session, e.w.singleRouteDialog(m.Session, 3*time.Second))
	var got proto.OperationStatus
	er := e.w.wait(id, &got)
	require.That(t, er == nil && got.State == "accepted" && got.NativeReceipt == "A" && got.Reason == "" && !got.NotDelivered, er, got)

	// A premature terminal can race the submit reply. No end is possible before abort.
	until := time.Now().Add(200 * time.Millisecond)
	waitFor(t, 3*time.Second, "held turn stays accepted", func() bool {
		op := e.op(in.OperationID)
		require.That(t, op == got, op)
		return time.Now().After(until)
	})
	require.That(t, e.local(in) == got)
	active := e.w.snapshot(m.Session).Meta
	require.That(t, active.Busy, active)
	e.w.call(proto.MethodSessionAbort, proto.SessionRef{Session: m.Session, BindingEpoch: &active.BindingEpoch, Operation: in.OperationID}, nil)
	op := e.await(t, in.OperationID, "failed")
	require.That(t, op.Reason == "interrupted" && op.NativeReceipt == "A" && !op.NotDelivered, op)
	require.That(t, e.cxCount(t, "turn/interrupt") == 1 && e.cxCount(t, "turn/start") == 1, "unexpected interrupt or start count")
}

func TestCodexSameKeyContradictoryEnd(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{
		"startTurnId": "A", "beforeStartedIDs": []string{"A"}, "startAckAfterEnd": "inProgress", "failTurn": true,
	})
	in := localInput(m, e.cx, "conflict", "first")
	e.local(in)
	var op proto.OperationStatus
	waitFor(t, 3*time.Second, "contradictory terminal settled", func() bool {
		op = e.op(in.OperationID)
		return op.State != "accepted" || op.Reason != ""
	})
	require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown" && op.NativeReceipt == "A" && !op.NotDelivered, op)
	require.That(t, e.local(in) == op && e.cxCount(t, "turn/start") == 1, "unexpected retry or resend")
}

func TestStickyThreadErrorRecovery(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	cfg := filepath.Join(e.cxHome, "fixture.json")
	writeJSON(t, cfg, map[string]any{"failTurn": true, "stickyError": true})
	first := localInput(m, e.cx, "failed", "first")
	require.That(t, e.local(first).State == "accepted")
	op := e.await(t, first.OperationID, "failed")
	require.That(t, op.Reason == "turn_failed" && !op.NotDelivered && op.NativeReceipt != "", op)
	epoch := e.w.snapshot(m.Session).Meta.BindingEpoch
	blocked := e.local(localInput(m, e.cx, "blocked", "not sent"))
	require.That(t, blocked.State == "failed" && blocked.Reason == "not_accepted" && blocked.NotDelivered && blocked.NativeReceipt == "", blocked)
	e.w.fails(proto.CodeBusy, proto.MethodSessionClose, proto.SessionCloseParams{Session: m.Session})
	require.That(t, e.cxCount(t, "turn/start") == 1, "admitted before idle")

	// Only an explicit user decision can retire the unverified writer. It
	// neither replays the failed operation nor authorizes an automatic send.
	e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: m.Session, Force: true, BindingEpoch: &epoch}, nil)
	writeJSON(t, cfg, map[string]any{})
	require.That(t, e.local(first) == op)
	e.submitCompleted(t, m.Session, e.cx, "next", "explicit next")
	require.That(t, e.w.snapshot(m.Session).Meta.BindingEpoch != epoch && e.cxCount(t, "turn/start") == 2, "unexpected writer or replay")
}

func TestUnrecordableTurnReceipt(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"startTurnId": "opaque id"})
	v := proto.SubmitParams{Session: m.Session, Text: "once", RouteID: e.cx, OperationID: "bad-id"}
	var op proto.OperationStatus
	er := e.w.wait(e.w.send(proto.MethodSessionSubmit, v), &op)
	saved := e.op(v.OperationID)
	require.That(t, er == nil && op == saved && saved.State == "unknown" && !saved.NotDelivered && saved.NativeReceipt == "", er, op, saved)
	replayed := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, v)
	require.That(t, replayed == saved && e.cxCount(t, "turn/start") == 1, replayed)
	waitFor(t, 3*time.Second, "native terminal projected", func() bool {
		snap := e.w.snapshot(m.Session)
		return len(snap.Items) >= 3 && !snap.Meta.Busy
	})
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
	e.submitCompleted(t, m.Session, e.cx, "fresh", "explicit next")
	require.That(t, e.op(v.OperationID) == saved && e.cxCount(t, "turn/start") == 2, "new turn changed prior receipt")
}

func TestAcceptedIndexWriteFence(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	daemon.InstallAcceptedWriteFailure(e.s)
	v := proto.SubmitParams{Session: m.Session, Text: "once", RouteID: e.cx, OperationID: "write-failure"}
	er := e.w.wait(e.w.send(proto.MethodSessionSubmit, v), nil)
	require.That(t, er != nil && er.Code == proto.CodeUnknown && er.Reason == "reconciliation_required", er)
	checkReconcileBlocked(t, e, m.Session)
	e.await(t, "write-failure", "completed")
	require.That(t, e.cxCount(t, "turn/start") == 1, "unexpected send")
}
func TestReconcileCodexRestart(t *testing.T) {
	for _, mode := range []string{"completed", "missing", "ack_first", "cleanup_pending_submit"} {
		t.Run(mode, func(t *testing.T) {
			e := queueEdgeFixture(t)
			m := discoveredCodex(t, e)
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"withholdTerminal": true})
			e.submit(m.Session, e.cx, "tail", "before", "accepted")
			path := filepath.Join(e.cxHome, "fixture-threads", m.NativeID+".json")
			waitFor(t, 3*time.Second, "native turn completed before daemon stop", func() bool {
				var thread struct{ Turns []struct{ Status string } }
				data, err := os.ReadFile(path)
				return err == nil && json.Unmarshal(data, &thread) == nil && len(thread.Turns) == 2 && thread.Turns[1].Status == "completed"
			})
			prior := e.op("tail")
			require.That(t, prior.State == "accepted", prior)
			e.stop()
			b, err := os.ReadFile(path)
			require.NoError(t, err)
			var row map[string]any
			require.NoError(t, json.Unmarshal(b, &row))
			if mode == "missing" {
				row["turns"] = row["turns"].([]any)[:1] // another completed turn is not evidence
				writeJSON(t, path, row)
			}
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
			e.fixture, e.stop = recoveryDaemon(t, e.cfg)
			e.w = recoveryPeer(t, e.fixture)
			if mode == "ack_first" {
				e.w.call(proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "tail"}, nil)
			}
			var release func()
			if mode == "cleanup_pending_submit" {
				release = daemon.HoldWriterCleanup(t, e.s, "cx")
			}
			o := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID})
			h := o.Session.Session
			op := e.op("tail")
			if release != nil {
				require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown", op)
				checkWriterRefusal(t, e, h, "cleanup_pending")
				release()
				e.w.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID}, nil)
				e.await(t, "tail", "completed")
			}
			if mode == "missing" {
				require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown", op)
				ackAndWaitForWritable(t, e, h)
			}
			require.That(t, (mode != "completed" || op.State == "completed") && (mode != "ack_first" || op.State == "acknowledged"), op)
			require.That(t, e.cxCount(t, "turn/start") == 1, "reconciliation sent input")
			e.submit(h, e.cx, "fresh", "after", "accepted")
			e.await(t, "fresh", "completed")
			require.That(t, e.cxCount(t, "turn/start") == 2, "unexpected native dispatch count")
		})
	}
}

func checkWriterRefusal(t *testing.T, e edgeFixture, h, reason string) {
	t.Helper()
	p := proto.SubmitParams{Session: h, RouteID: e.cx, OperationID: "blocked", Text: "blocked"}
	op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, p)
	require.That(t, op.State == "failed" && op.NotDelivered && op.Reason == reason, op)
	require.That(t, e.op("blocked") == op, op)
}

func checkReconcileBlocked(t *testing.T, e edgeFixture, h string) {
	t.Helper()
	p := proto.SubmitParams{Session: h, RouteID: e.cx, OperationID: "blocked", Text: "blocked"}
	er := e.w.wait(e.w.send(proto.MethodSessionSubmit, p), nil)
	require.That(t, er != nil && er.Code == proto.CodeUnavailable && er.Reason == "reconciliation_required", er)
	e.w.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: p.OperationID})
}
func ackAndWaitForWritable(t *testing.T, e edgeFixture, h string) {
	t.Helper()
	ack := callResult[proto.OperationStatus](e.w, proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "tail"})
	require.That(t, ack.State == "acknowledged", ack)
	waitForAcknowledgedRelease(t, e, h, false)
}
func waitForAcknowledgedRelease(t *testing.T, e edgeFixture, h string, reopen bool) {
	t.Helper()
	// Acknowledgement replay is read-only. When cleanup fenced the original
	// probe, reopening can request a fresh one without risking a submit.
	idx, err := catalog.Open(e.cfg.StateDir, backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	logical := e.w.snapshot(h).Meta.LogicalID
	waitFor(t, 5*time.Second, "idle proof releases acknowledged submit", func() bool {
		err := idx.CheckTail(t.Context(), logical)
		require.That(t, err == nil || errors.Is(err, catalog.ErrUnresolved), err)
		if err != nil {
			ack := callResult[proto.OperationStatus](e.w, proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "tail"})
			require.That(t, ack.State == "acknowledged", ack)
			if reopen {
				opened := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logical})
				require.That(t, opened.Session.Session == h, opened.Session)
			}
		}
		return err == nil
	})
	op := e.op("tail")
	require.That(t, op.State == "acknowledged", op)
}
func TestReconcileCodexWriterReleased(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"holdTurn": true, "processLocalRun": true})
	e.submit(m.Session, e.cx, "tail", "before", "accepted")
	e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: m.Session, Force: true}, nil)
	e.await(t, "tail", "failed") // operations.get is not a reconciliation trigger
	op := e.op("tail")
	require.That(t, op.Reason == "interrupted" && e.cxCount(t, "turn/start") == 1, op)
}

func TestReconcileCodexAbandonedTurn(t *testing.T) {
	for _, mode := range []string{"in_progress", "lost_ack", "lost_ack_unreadable", "lost_ack_fresh"} {
		t.Run(mode, func(t *testing.T) {
			e := queueEdgeFixture(t)
			m := discoveredCodex(t, e)
			cfg := filepath.Join(e.cxHome, "fixture.json")
			writeJSON(t, cfg, map[string]any{"holdTurn": true, "processLocalRun": true, "lostTurnAck": mode != "in_progress"})
			want := "accepted"
			if mode != "in_progress" {
				want = "unknown"
			}
			e.submit(m.Session, e.cx, "tail", "before", want)
			e.stop()
			data, err := os.ReadFile(filepath.Join(e.cxHome, "fixture-threads", m.NativeID+".json"))
			require.NoError(t, err)
			var row struct{ Turns []struct{ Status string } }
			err = json.Unmarshal(data, &row)
			require.That(t, err == nil && len(row.Turns) == 2 && row.Turns[1].Status == "inProgress", "missing durable inProgress turn", row, err)
			writeJSON(t, cfg, map[string]any{})
			e.fixture, e.stop = recoveryDaemon(t, e.cfg)
			e.w = recoveryPeer(t, e.fixture)
			resumes := e.cxCount(t, "thread/resume")
			var release func()
			if mode == "lost_ack_unreadable" {
				// No actor: acknowledge runs its cold probe before replying. Restore
				// readability but keep local writer cleanup pending across open and rejection.
				writeJSON(t, cfg, map[string]any{"unavailable": []string{"thread/read"}})
				e.w.call(proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "tail"}, nil)
				release = daemon.HoldWriterCleanup(t, e.s, "cx")
				writeJSON(t, cfg, map[string]any{})
			}
			opened := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID})
			h := opened.Session.Session
			op := e.op("tail")
			if mode == "in_progress" {
				require.That(t, op.State == "failed" && op.Reason == "interrupted", op)
			} else if release != nil {
				require.That(t, op.State == "acknowledged" && op.NativeReceipt == "", op)
				checkWriterRefusal(t, e, h, "cleanup_pending")
				release()
				waitForAcknowledgedRelease(t, e, h, true)
			} else {
				require.That(t, op.State == "unknown" && op.NativeReceipt == "", op)
				if mode == "lost_ack" {
					ackAndWaitForWritable(t, e, h)
				}
			}
			require.That(t, e.cxCount(t, "turn/start") == 1 && e.cxCount(t, "thread/resume") == resumes, "reconciliation opened a writer or dispatched")
			e.submit(h, e.cx, "fresh", "after", "accepted")
			e.await(t, "fresh", "completed")
			if mode == "lost_ack_fresh" {
				require.That(t, e.op("tail") == op, op)
			}
			require.That(t, e.cxCount(t, "turn/start") == 2, "unexpected native dispatch count")
		})
	}
}
