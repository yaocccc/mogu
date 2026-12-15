//go:build linux

package daemon_test

import (
	"database/sql"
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

func TestLogicalDeleteNeverForcesRunningLegacyPrompt(t *testing.T) {
	e := queueEdgeFixture(t)
	old := e.connect(t)
	o := old.create()
	old.call(proto.MethodSessionPrompt, proto.PromptParams{Session: o.Session, Text: "warm"}, nil)
	old.until(o.Session, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Items) > 0 })
	var opened proto.SessionOpened
	waitFor(t, 3*time.Second, "adopt legacy file", func() bool {
		return e.w.wait(e.w.send(proto.MethodSessionOpen, proto.SessionOpenParams{File: o.File}), &opened) == nil && opened.Session.LogicalID != ""
	})
	old.call(proto.MethodSessionPrompt, proto.PromptParams{Session: o.Session, Text: "/fixture-hold"}, nil)
	old.until(o.Session, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Busy })
	pid, _ := e.piCalls(t)
	for _, force := range []bool{false, true} {
		params := map[string]any{"logicalId": opened.Session.LogicalID}
		if force {
			params["force"] = true
		}
		if err := e.w.wait(e.w.send(proto.MethodSessionsDelete, params), nil); err == nil {
			t.Fatal("deleted running prompt", force)
		}
		if _, err := os.Stat(o.File); err != nil || !alive(pid) || !old.snapshot(o.Session).Meta.Busy {
			t.Fatal("interrupted or deleted running prompt", force, err)
		}
	}
}

func TestColdPiRecoversLegacyNextSteerAndAccepted(t *testing.T) {
	e := queueEdgeFixture(t)
	m := e.warmPi(t, "warm", "warm")
	e.submit(m.Session, e.pi, "ordinary", "/fixture-hold", m.SelectionVersion, "accepted")
	e.stop()
	// Seed the exact old ledger while its daemon is offline. The ordinary accepted
	// row has no terminal_unknown category until startup recovery.
	db, err := sql.Open("sqlite", filepath.Join(e.cfg.StateDir, "sessions", "index.sqlite"))
	require.NoError(t, err)
	for _, intent := range []string{"next", "steer"} {
		id := "old-" + intent
		if _, err = db.Exec(`INSERT INTO operations(operation_id,kind,logical_id,request_digest,route,thinking,expected_version,stage,native_receipt,error_category,created,updated) SELECT ?,?,logical_id,request_digest,route,thinking,expected_version,'acknowledged',native_receipt,'terminal_unknown',created,updated FROM operations WHERE operation_id='ordinary'`, id, "submit:"+intent); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(`INSERT INTO tail_fences VALUES(?,?)`, m.LogicalID, id); err != nil {
			t.Fatal(err)
		}
	}
	// Recreate the v6 scan columns and root pins before exercising the upgrade.
	if _, err = db.Exec(`ALTER TABLE native_sessions ADD COLUMN discovery_batch INTEGER NOT NULL DEFAULT 0;
		CREATE TABLE discovery_state(instance TEXT NOT NULL, namespace TEXT NOT NULL, generation INTEGER NOT NULL, complete INTEGER NOT NULL CHECK(complete IN(0,1)), availability TEXT NOT NULL, incremental_position TEXT NOT NULL DEFAULT '', PRIMARY KEY(instance,namespace));
		INSERT INTO discovery_state SELECT instance,namespace,1,1,CASE storage_changed WHEN 1 THEN 'storage_changed' ELSE 'available' END,root_id FROM discovery_roots;
		DROP TABLE discovery_roots;
		UPDATE operations SET stage='accepted',error_category='' WHERE operation_id='ordinary'; DROP TABLE native_dispatch; DROP TABLE turn_targets; PRAGMA user_version=6`); err != nil {
		t.Fatal(err)
	}
	require.NoError(t, db.Close())
	restartEdge(t, &e)
	m = coldEdge(t, e, m.LogicalID)
	if len(m.PendingOperations) != 0 || m.QueuePaused || e.op("ordinary").Reason != "interrupted" || e.op("old-next").State != "acknowledged" || e.op("old-steer").State != "acknowledged" {
		t.Fatal(m, e.op("ordinary"))
	}
	e.submit(m.Session, e.pi, "new", "fresh", m.SelectionVersion, "accepted")
	e.await(t, "new", "completed")
	_, inputs := e.piCalls(t)
	require.That(t, slices.Equal(inputs, []string{"warm", "/fixture-hold", "fresh"}), inputs)
}

func TestControllerPiLogicalMutationRequiresNativeIdle(t *testing.T) {
	e, m := controllerPi(t)
	e.submit(m.Session, e.pi, "wake", "hello", m.SelectionVersion, "accepted")
	e.await(t, "wake", "completed")
	pid, _ := e.piCalls(t)
	gate := filepath.Join(e.root, "hold-controller-idle")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	path := filepath.Join(e.root, "secondary", "sessions", "proj", "existing.jsonl")
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	for _, method := range []string{proto.MethodSessionsRename, proto.MethodSessionsDelete} {
		if e := e.w.wait(e.w.send(method, map[string]any{"logicalId": m.LogicalID, "name": "refused", "force": true}), nil); e == nil {
			t.Fatal("ignored idle refusal", method)
		}
		after, err := os.ReadFile(path)
		require.That(t, err == nil && string(before) == string(after) && alive(pid), "changed writer/history", method, err)
	}
	if _, err := os.Stat(filepath.Join(e.root, "controller-idle-probed")); err != nil {
		t.Fatal("no native probe", err)
	}
	require.NoError(t, os.Remove(gate))
	e.w.call(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: m.LogicalID, Name: "renamed"}, nil)
	require.That(t, !alive(pid) && e.w.snapshot(m.Session).Meta.Name == "renamed", "idle writer not released before rename")
}

func TestSecondaryPiReconcilesOnIdleEvidence(t *testing.T) {
	for _, mode := range []string{"cold", "ack_cold", "ack_handle", "submit", "resume", "release"} {
		t.Run(mode, func(t *testing.T) {
			e, m := controllerPi(t)
			e.submit(m.Session, e.pi, "old", "/controller-hold", m.SelectionVersion, "accepted")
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
					if op := e.op("old"); op.State != "accepted" || op.Reason != "terminal_unknown" {
						t.Fatal(op)
					}
					release()
					switch mode {
					case "ack_handle":
						e.w.call(proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "old"}, nil)
					case "submit":
						checkReconcileBlockedSecondary(t, e, m)
					case "resume":
						if err := e.w.wait(e.w.send(proto.MethodSessionResumePending, proto.SessionRef{Session: m.Session}), nil); err == nil {
							t.Fatal("missing refusal")
						}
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
			e.submit(m.Session, e.pi, "new", "fresh", m.SelectionVersion, "accepted")
			e.await(t, "new", "completed")
		})
	}
}
func checkReconcileBlockedSecondary(t *testing.T, e edgeFixture, m proto.SessionMeta) {
	t.Helper()
	v := proto.SubmitParams{Session: m.Session, RouteID: e.pi, OperationID: "must-not-send", Intent: "next", Text: "blocked", ExpectedSelectionVersion: &m.SelectionVersion}
	if err := e.w.wait(e.w.send(proto.MethodSessionSubmit, v), nil); err == nil || err.Reason != "reconciliation_required" {
		t.Fatal(err)
	}
}

func TestHandoffActiveMemberReconcilesOnRestart(t *testing.T) {
	for _, target := range []string{"codex", "pi"} {
		t.Run(target, func(t *testing.T) {
			e := legacyQueueEdgeFixture(t)
			m := e.warmPi(t, "warm", "warm")
			v := e.pick(m.Session, e.cx, m.SelectionVersion)
			e.submit(m.Session, e.cx, "handoff", "to codex", v, "accepted")
			e.await(t, "handoff", "completed")
			r, text, want := e.cx, "interrupted connection", "completed"
			if target == "pi" {
				r, text, want = e.pi, "/controller-hold", "failed"
				v = e.pick(m.Session, r, v)
				e.submit(m.Session, r, "back", "to pi", v, "accepted")
				e.await(t, "back", "completed")
			} else {
				writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"withholdTerminal": true})
			}
			e.submit(m.Session, r, "in-flight", text, v, "accepted")
			_, inputs := e.piCalls(t)
			cx := e.cxCount(t, "turn/start")
			e.stop()
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{})
			restartEdge(t, &e)
			m = coldEdge(t, e, m.LogicalID)
			op := e.await(t, "in-flight", want)
			if target == "pi" && op.Reason != "interrupted" || len(m.PendingOperations) > 0 || m.QueuePaused || m.ReadOnly {
				t.Fatal(m, op)
			}
			_, after := e.piCalls(t)
			require.That(t, slices.Equal(after, inputs) && e.cxCount(t, "turn/start") == cx, "replayed on reopen")
			e.submit(m.Session, r, "new", "fresh", v, "accepted")
			e.await(t, "new", "completed")
			_, after = e.piCalls(t)
			if target == "pi" && !slices.Equal(after, append(inputs, "fresh")) || target == "codex" && e.cxCount(t, "turn/start") != cx+1 {
				t.Fatal("unexpected native dispatches", after)
			}
		})
	}
}
