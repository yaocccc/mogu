//go:build linux

package daemon_test

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func restartEdge(t *testing.T, e *edgeFixture) {
	t.Helper()
	e.fixture, e.stop = recoveryDaemon(t, e.cfg)
	e.w = recoveryPeer(t, e.fixture)
}
func coldEdge(t *testing.T, e edgeFixture, id string) proto.SessionMeta {
	t.Helper()
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: id})
	return e.w.snapshot(o.Session.Session).Meta
}

func TestLogicalDeleteNeverForcesRunningPiSubmit(t *testing.T) {
	t.Parallel()
	e := piEdgeFixture(t)
	writer := e.connect(t)
	o := writer.create()
	warm := writer.turn(o, "warm")
	writer.until(o.Session, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Items) > 0 })
	writer.waitCompleted(t, &warm, warm.OperationID, 3*time.Second, "warm turn settled")
	opened := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: o.LogicalID})
	require.That(t, opened.Session.Session == o.Session && opened.Session.LogicalID != "", opened)
	held := writer.turn(o, "/fixture-hold")
	writer.until(o.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Busy })
	pid, _ := e.piCalls(t)
	for _, force := range []bool{false, true} {
		params := map[string]any{"logicalId": opened.Session.LogicalID}
		if force {
			params["force"] = true
		}
		require.That(t, e.w.wait(e.w.send(proto.MethodSessionsDelete, params), nil) != nil, "deleted running prompt", force)
		_, err := os.Stat(o.File)
		require.That(t, err == nil && alive(pid) && e.op(held.OperationID).State == "accepted" && writer.snapshot(o.Session).Meta.Busy, "interrupted or deleted running prompt", force, err)
	}
}

func TestColdPiRecoversAcknowledgedNextSteerAndAccepted(t *testing.T) {
	t.Parallel()
	e := piEdgeFixture(t)
	m := e.warmPi(t, "warm", "warm")
	e.submit(m.Session, e.pi, "ordinary", "/fixture-hold", "accepted")
	e.stop()
	// Seed acknowledged receipts while the daemon is offline. The ordinary accepted
	// row has no terminal_unknown category until startup recovery.
	db, err := sql.Open("sqlite", filepath.Join(e.cfg.StateDir, "sessions", "index.sqlite"))
	require.NoError(t, err)
	intents := []string{"next", "steer"}
	for _, intent := range intents {
		id := "old-" + intent
		_, err = db.Exec(`INSERT INTO operations(operation_id,kind,logical_id,request_digest,route,thinking,stage,native_receipt,error_category,created,updated,tail_fenced) SELECT ?,?,logical_id,request_digest,route,thinking,'acknowledged',native_receipt,'terminal_unknown',created,updated,1 FROM operations WHERE operation_id='ordinary' AND logical_id=?`, id, "submit:"+intent, m.LogicalID)
		require.NoError(t, err)
	}
	if _, err = db.Exec(`UPDATE operations SET stage='accepted',error_category='' WHERE operation_id='ordinary'`); err != nil {
		t.Fatal(err)
	}
	require.NoError(t, db.Close())
	restartEdge(t, &e)
	m = coldEdge(t, e, m.LogicalID)
	require.That(t, len(m.PendingOperations) == 0 && !m.QueuePaused && e.op("ordinary").Reason == "interrupted", m, e.op("ordinary"))
	for _, intent := range intents {
		op := e.op("old-" + intent)
		require.That(t, op.State == "acknowledged", op)
	}
	e.submitCompleted(t, m.Session, e.pi, "new", "fresh")
	e.requirePiInputs(t, "warm", "/fixture-hold", "fresh")
}

func TestControllerPiLogicalMutationRequiresNativeIdle(t *testing.T) {
	t.Parallel()
	e, m := controllerPi(t)
	e.submitCompleted(t, m.Session, e.pi, "wake", "hello")
	pid, _ := e.piCalls(t)
	gate := filepath.Join(e.root, "hold-controller-idle")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	path := filepath.Join(e.root, "secondary", "sessions", "proj", "existing.jsonl")
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	e.w.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: m.LogicalID, Name: "while busy"}, nil)
	require.That(t, e.w.snapshot(m.Session).Meta.Name == "while busy", "busy alias missing")
	require.That(t, e.w.wait(e.w.send(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: m.LogicalID, Force: true}), nil) != nil, "ignored idle refusal")
	after, err := os.ReadFile(path)
	require.That(t, err == nil && string(before) == string(after) && alive(pid), "changed writer/history", err)
	_, err = os.Stat(filepath.Join(e.root, "controller-idle-probed"))
	require.That(t, err == nil, "no native probe", err)
	require.NoError(t, os.Remove(gate))
	e.w.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: m.LogicalID, Name: "renamed"}, nil)
	require.That(t, alive(pid) && e.w.snapshot(m.Session).Meta.Name == "renamed", "rename disturbed live writer")
}

func TestSecondaryPiReconcilesOnIdleEvidence(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"cold", "ack_cold", "ack_handle", "submit", "resume", "release"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			e, m := controllerPi(t)
			e.submit(m.Session, e.pi, "old", "/controller-hold", "accepted")
			if mode == "release" {
				e.w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: m.Session, Force: true}, nil)
			} else {
				e.stop()
				restartEdge(t, &e)
				if mode == "ack_cold" {
					e.w.call(proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "old"}, nil)
				}
				var release func()
				if mode == "ack_handle" || mode == "submit" || mode == "resume" {
					release = daemon.HoldWriterCleanup(t, e.s, "secondary")
				}
				m = coldEdge(t, e, m.LogicalID)
				if release != nil {
					op := e.op("old")
					require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown", op)
					release()
					switch mode {
					case "ack_handle":
						e.w.call(proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "old"}, nil)
					case "submit":
						checkReconcileBlockedSecondary(t, e, m)
					case "resume":
						require.That(t, e.w.wait(e.w.send(proto.MethodSessionResumePending, proto.SessionRef{Session: m.Session}), nil) != nil, "missing refusal")
					}
				}
			}
			if mode == "ack_cold" || mode == "ack_handle" {
				if e.op("old").State != "acknowledged" {
					t.Fatal(e.op("old"))
				}
			} else {
				op := e.await(t, "old", "failed")
				require.That(t, op.Reason == "interrupted", op)
			}
			m = coldEdge(t, e, m.LogicalID)
			// Acknowledgement is not a dispatch permit. On an existing
			// handle the independent idle proof is published asynchronously.
			e.w.until(m.Session, 5*time.Second, func(s proto.Snapshot) bool {
				return !s.Meta.ReadOnly && slices.Contains(s.Meta.Intents, "next")
			})
			e.submitCompleted(t, m.Session, e.pi, "new", "fresh")
			e.requirePiInputs(t, "/controller-hold", "fresh")
		})
	}
}
func checkReconcileBlockedSecondary(t *testing.T, e edgeFixture, m proto.SessionMeta) {
	t.Helper()
	v := proto.SubmitParams{Session: m.Session, RouteID: e.pi, OperationID: "must-not-send", Intent: "next", Text: "blocked"}
	err := e.w.wait(e.w.send(proto.MethodSessionSubmit, v), nil)
	require.That(t, err != nil && err.Reason == "reconciliation_required", err)
}

func TestHandoffActiveMemberReconcilesOnRestart(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"codex", "pi"} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			e := queueEdgeFixture(t)
			m := e.warmPi(t, "warm", "warm")
			e.await(t, "pi-create", "bound")
			draft := callResult[proto.SessionHandoffResult](e.w, proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: m.Session, TargetBackend: "cx"})
			next := e.newEdgeSession(e.cx, "handoff-cx")
			e.submitCompleted(t, next.Session, e.cx, "handoff", draft.Text+"to codex")
			m = coldEdge(t, e, next.LogicalID)
			r, text, want := e.cx, "interrupted connection", "completed"
			if target == "pi" {
				r, text, want = e.pi, "/controller-hold", "failed"
				backDraft := callResult[proto.SessionHandoffResult](e.w, proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: m.Session, TargetBackend: "pi"})
				back := e.newEdgeSession(e.pi, "handoff-pi")
				e.submitCompleted(t, back.Session, r, "back", backDraft.Text+"to pi")
				e.await(t, "handoff-pi", "bound")
				m = coldEdge(t, e, back.LogicalID)
			} else {
				writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"withholdTerminal": true})
			}
			e.submit(m.Session, r, "in-flight", text, "accepted")
			if target == "codex" {
				// The first turn is the handoff. Crash only after the second is
				// durable in Codex but still unsettled in the daemon ledger.
				path := filepath.Join(e.cxHome, "fixture-threads", m.NativeID+".json")
				waitFor(t, 3*time.Second, "native in-flight turn completed before stop", func() bool {
					var thread struct{ Turns []struct{ Status string } }
					data, err := os.ReadFile(path)
					require.NoError(t, err)
					require.NoError(t, json.Unmarshal(data, &thread))
					return len(thread.Turns) == 2 && thread.Turns[1].Status == "completed"
				})
				prior := e.op("in-flight")
				require.That(t, prior.State == "accepted", prior)
			}
			_, inputs := e.piCalls(t)
			cx := e.cxCount(t, "turn/start")
			e.stop()
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
			restartEdge(t, &e)
			m = coldEdge(t, e, m.LogicalID)
			op := e.await(t, "in-flight", want)
			require.That(t, (target != "pi" || op.Reason == "interrupted") && len(m.PendingOperations) == 0 && !m.QueuePaused && !m.ReadOnly, m, op)
			_, after := e.piCalls(t)
			require.That(t, slices.Equal(after, inputs) && e.cxCount(t, "turn/start") == cx, "replayed on reopen")
			e.submitCompleted(t, m.Session, r, "new", "fresh")
			_, after = e.piCalls(t)
			require.That(t, !(target == "pi" && !slices.Equal(after, append(inputs, "fresh"))) && !(target == "codex" && e.cxCount(t, "turn/start") != cx+1), "unexpected native dispatches", after)
		})
	}
}
