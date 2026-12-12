//go:build linux

package daemon_test

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/native"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// The child owns the same native writer lock as a second daemon process.
func TestCodexLeaseHolderProcess(t *testing.T) {
	root := os.Getenv("MOGU_TEST_HELD_CODEX_ROOT")
	if root == "" {
		return
	}
	scope, err := native.NewScope(root, "")
	require.NoError(t, err)
	key, err := scope.Key(os.Getenv("MOGU_TEST_HELD_THREAD"))
	require.NoError(t, err)
	lease, err := scope.Acquire(key)
	require.NoError(t, err)
	if _, err = os.Stdout.Write([]byte("!")); err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
	if err = lease.Close(); err != nil {
		t.Fatal(err)
	}
}
func holdCodexLease(t *testing.T, root, id string) func() {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCodexLeaseHolderProcess$")
	cmd.Env = append(os.Environ(), "MOGU_TEST_HELD_CODEX_ROOT="+root, "MOGU_TEST_HELD_THREAD="+id)
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(func() {
		in.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(release)
	var ready [1]byte
	if _, err = io.ReadFull(out, ready[:]); err != nil || ready[0] != '!' {
		t.Fatal("external lease not ready", err)
	}
	return release
}
func checkReconcileBlocked(t *testing.T, e edgeFixture, h string, v uint64) {
	t.Helper()
	p := proto.SubmitParams{Session: h, RouteID: e.cx, ExpectedSelectionVersion: &v, OperationID: "blocked", Intent: "next", Text: "blocked"}
	er := e.w.wait(e.w.send(proto.MethodSessionSubmit, p), nil)
	require.That(t, er != nil && er.Code == proto.CodeUnavailable && er.Reason == "reconciliation_required", er)
}
func ackAndWaitForWritable(t *testing.T, e edgeFixture, h string) {
	t.Helper()
	var ack proto.OperationStatus
	e.w.call(proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "tail"}, &ack)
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
	if op := e.op("tail"); op.State != "acknowledged" {
		t.Fatal(op)
	}
}
func TestReconcileCodexWriterReleased(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"holdTurn": true, "processLocalRun": true})
	e.submit(m.Session, e.cx, "tail", "before", m.SelectionVersion, "accepted")
	e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: m.Session, Force: true}, nil)
	e.await(t, "tail", "failed") // operations.get is not a reconciliation trigger
	if op := e.op("tail"); op.Reason != "interrupted" || e.cxCount(t, "turn/start") != 1 {
		t.Fatal(op)
	}
}

func TestReconcileCodexAbandonedTurn(t *testing.T) {
	for _, mode := range []string{"in_progress", "lost_ack", "lost_ack_unreadable"} {
		t.Run(mode, func(t *testing.T) {
			e := queueEdgeFixture(t)
			m := discoveredCodex(t, e)
			cfg := filepath.Join(e.cxHome, "fixture.json")
			writeJSON(t, cfg, map[string]any{"holdTurn": true, "processLocalRun": true, "lostTurnAck": mode != "in_progress"})
			want := "accepted"
			if mode != "in_progress" {
				want = "unknown"
			}
			e.submit(m.Session, e.cx, "tail", "before", m.SelectionVersion, want)
			e.stop()
			data, err := os.ReadFile(filepath.Join(e.cxHome, "fixture-threads", m.NativeID+".json"))
			require.NoError(t, err)
			var row struct{ Turns []struct{ Status string } }
			if err = json.Unmarshal(data, &row); err != nil || len(row.Turns) != 2 || row.Turns[1].Status != "inProgress" {
				t.Fatal("missing durable inProgress turn", row, err)
			}
			writeJSON(t, cfg, map[string]any{})
			e.fixture, e.stop = recoveryDaemon(t, e.cfg)
			e.w = recoveryPeer(t, e.fixture)
			resumes := e.cxCount(t, "thread/resume")
			var release func()
			if mode == "lost_ack_unreadable" {
				// No actor: acknowledge runs its cold probe before replying. Restore
				// readability but hold the writer lock across open and the rejection.
				writeJSON(t, cfg, map[string]any{"unavailable": []string{"thread/read"}})
				e.w.call(proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "tail"}, nil)
				release = holdCodexLease(t, e.cxHome, m.NativeID)
				writeJSON(t, cfg, map[string]any{})
			}
			var opened proto.SessionOpened
			e.w.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID}, &opened)
			h := opened.Session.Session
			op := e.op("tail")
			if mode == "in_progress" {
				require.That(t, op.State == "failed" && op.Reason == "interrupted", op)
			} else if release != nil {
				require.That(t, op.State == "acknowledged" && op.NativeReceipt == "", op)
				checkReconcileBlocked(t, e, h, m.SelectionVersion)
				release()
				waitForAcknowledgedRelease(t, e, h)
			} else {
				require.That(t, op.State == "unknown" && op.NativeReceipt == "", op)
				checkReconcileBlocked(t, e, h, m.SelectionVersion)
				ackAndWaitForWritable(t, e, h)
			}
			require.That(t, e.cxCount(t, "turn/start") == 1 && e.cxCount(t, "thread/resume") == resumes, "reconciliation opened a writer or dispatched")
			e.submit(h, e.cx, "fresh", "after", m.SelectionVersion, "accepted")
			e.await(t, "fresh", "completed")
			require.That(t, e.cxCount(t, "turn/start") == 2, "unexpected native dispatch count")
		})
	}
}
