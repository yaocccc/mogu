//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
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
func codexEdgeFixture(t *testing.T, configure ...func(*daemon.Config)) edgeFixture {
	t.Helper()
	cfg := edgeBackendConfig(t)
	cfg.BackendConfigs = cfg.BackendConfigs[1:2]
	root, cx := cfg.Cwd, cfg.BackendConfigs[0].Root
	for _, fn := range configure {
		fn(&cfg)
	}
	f, stop := recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	pv := callResult[proto.ModelsPreviewResult](w, "models.preview", proto.ModelsPreviewParams{Cwd: root})
	ef := edgeFixture{fixture: f, cxHome: cx, w: w, cfg: cfg, stop: stop}
	ef.bindEdgeRoutes(pv.Routes)
	require.That(t, ef.cx != "", pv.Routes)
	return ef
}

func TestColdDiscoveredCodexSubmit(t *testing.T) {
	t.Parallel()
	e := codexEdgeFixture(t)
	m := discoveredCodex(t, e)
	e.submit(m.Session, e.cx, "first", "from cli", "accepted")
	e.await(t, "first", "completed")
}
func TestAcceptedIndexWriteFence(t *testing.T) {
	t.Parallel()
	e := codexEdgeFixture(t, func(c *daemon.Config) {
		daemon.SetReceiptRetryDelay(c, 250*time.Millisecond)
	})
	m := discoveredCodex(t, e)
	daemon.InstallAcceptedWriteFailure(e.s)
	v := proto.SubmitParams{Session: m.Session, Intent: "next", Text: "once", RouteID: e.cx, OperationID: "write-failure"}
	for _, method := range []string{proto.MethodSessionSubmit, proto.MethodSessionResumePending, proto.MethodSessionSubmit} {
		er := e.w.wait(e.w.send(method, v), nil)
		require.That(t, er != nil && er.Code == proto.CodeUnavailable && er.Reason == "reconciliation_required", method, er)
		v.OperationID = "new"
	}
	e.await(t, "write-failure", "completed")
	require.That(t, e.cxCount(t, "turn/start") == 1, "unexpected send")
}
func TestReconcileCodexRestart(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"completed", "missing", "ack_first", "cleanup_pending", "cleanup_pending_submit"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			e := codexEdgeFixture(t)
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
			if mode == "cleanup_pending" || mode == "cleanup_pending_submit" {
				release = daemon.HoldWriterCleanup(t, e.s, "cx")
			}
			o := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID})
			h := o.Session.Session
			op := e.op("tail")
			if release != nil {
				require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown", op)
				release()
				if mode == "cleanup_pending_submit" {
					checkReconcileBlocked(t, e, h)
				} else {
					er := e.w.wait(e.w.send(proto.MethodSessionResumePending, proto.SessionRef{Session: h}), nil)
					require.That(t, er != nil && er.Reason == "reconciliation_required", er)
				}
				e.await(t, "tail", "completed")
			}
			if mode == "missing" {
				require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown", op)
				er := e.w.wait(e.w.send(proto.MethodSessionResumePending, proto.SessionRef{Session: h}), nil)
				require.That(t, er != nil && er.Reason == "reconciliation_required", er)
				checkReconcileBlocked(t, e, h)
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

func checkReconcileBlocked(t *testing.T, e edgeFixture, h string) {
	t.Helper()
	p := proto.SubmitParams{Session: h, RouteID: e.cx, OperationID: "blocked", Intent: "next", Text: "blocked"}
	er := e.w.wait(e.w.send(proto.MethodSessionSubmit, p), nil)
	require.That(t, er != nil && er.Code == proto.CodeUnavailable && er.Reason == "reconciliation_required", er)
}
func ackAndWaitForWritable(t *testing.T, e edgeFixture, h string) {
	t.Helper()
	ack := callResult[proto.OperationStatus](e.w, proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "tail"})
	require.That(t, ack.State == "acknowledged", ack)
	waitForAcknowledgedRelease(t, e, h)
}
func waitForAcknowledgedRelease(t *testing.T, e edgeFixture, h string) {
	t.Helper()
	waitFor(t, 5*time.Second, "idle proof releases acknowledged submit", func() bool {
		er := e.w.wait(e.w.send(proto.MethodSessionResumePending, proto.SessionRef{Session: h}), nil)
		require.That(t, er == nil || er.Reason == "reconciliation_required", er)
		return er == nil
	})
	op := e.op("tail")
	require.That(t, op.State == "acknowledged", op)
}
func TestReconcileCodexWriterReleased(t *testing.T) {
	t.Parallel()
	e := codexEdgeFixture(t)
	m := discoveredCodex(t, e)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"holdTurn": true, "processLocalRun": true})
	e.submit(m.Session, e.cx, "tail", "before", "accepted")
	e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: m.Session, Force: true}, nil)
	e.await(t, "tail", "failed") // operations.get is not a reconciliation trigger
	op := e.op("tail")
	require.That(t, op.Reason == "interrupted" && e.cxCount(t, "turn/start") == 1, op)
}

func TestReconcileCodexAbandonedTurn(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"in_progress", "lost_ack", "lost_ack_unreadable"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			e := codexEdgeFixture(t)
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
				checkReconcileBlocked(t, e, h)
				release()
				waitForAcknowledgedRelease(t, e, h)
			} else {
				require.That(t, op.State == "unknown" && op.NativeReceipt == "", op)
				checkReconcileBlocked(t, e, h)
				ackAndWaitForWritable(t, e, h)
			}
			require.That(t, e.cxCount(t, "turn/start") == 1 && e.cxCount(t, "thread/resume") == resumes, "reconciliation opened a writer or dispatched")
			e.submit(h, e.cx, "fresh", "after", "accepted")
			e.await(t, "fresh", "completed")
			require.That(t, e.cxCount(t, "turn/start") == 2, "unexpected native dispatch count")
		})
	}
}
