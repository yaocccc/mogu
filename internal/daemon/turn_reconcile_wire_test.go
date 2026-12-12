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
	var opened proto.SessionOpened
	e.w.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: list.Sessions[0].LogicalID}, &opened)
	snap := e.w.snapshot(opened.Session.Session)
	if len(snap.Items) != 1 || snap.Items[0].Text != "CLI input" {
		t.Fatal(snap.Items)
	}
	m := snap.Meta
	if m.Phase != proto.PhaseCold || m.ReadOnly || m.SelectedRoute != "" {
		t.Fatal(m)
	}
	m.SelectionVersion = e.pick(m.Session, e.cx, m.SelectionVersion)
	return m
}
func TestColdDiscoveredCodexSubmit(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	e.submit(m.Session, e.cx, "first", "from cli", m.SelectionVersion, "accepted")
	e.await(t, "first", "completed")
}
func TestAcceptedIndexWriteFence(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	daemon.InstallAcceptedWriteFailure(e.s)
	v := proto.SubmitParams{Session: m.Session, ExpectedSelectionVersion: &m.SelectionVersion, Intent: "next", Text: "once", RouteID: e.cx, OperationID: "write-failure"}
	for _, method := range []string{proto.MethodSessionSubmit, proto.MethodSessionResumePending, proto.MethodSessionSubmit} {
		er := e.w.wait(e.w.send(method, v), nil)
		if er == nil || er.Code != proto.CodeUnavailable || er.Reason != "reconciliation_required" {
			t.Fatal(method, er)
		}
		v.OperationID = "new"
	}
	e.await(t, "write-failure", "completed")
	if e.cxCount(t, "turn/start") != 1 {
		t.Fatal("unexpected send")
	}
}
func TestReconcileCodexRestart(t *testing.T) {
	for _, mode := range []string{"completed", "missing", "ack_first", "lease_held", "lease_held_submit"} {
		t.Run(mode, func(t *testing.T) {
			e := queueEdgeFixture(t)
			m := discoveredCodex(t, e)
			writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"withholdTerminal": true})
			e.submit(m.Session, e.cx, "tail", "before", m.SelectionVersion, "accepted")
			path := filepath.Join(e.cxHome, "fixture-threads", m.NativeID+".json")
			waitFor(t, 3*time.Second, "native turn completed before daemon stop", func() bool {
				var thread struct{ Turns []struct{ Status string } }
				data, err := os.ReadFile(path)
				return err == nil && json.Unmarshal(data, &thread) == nil && len(thread.Turns) == 2 && thread.Turns[1].Status == "completed"
			})
			if op := e.op("tail"); op.State != "accepted" {
				t.Fatal(op)
			}
			e.stop()
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var row map[string]any
			if err = json.Unmarshal(b, &row); err != nil {
				t.Fatal(err)
			}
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
			if mode == "lease_held" || mode == "lease_held_submit" {
				release = holdCodexLease(t, e.cxHome, m.NativeID)
			}
			var o proto.SessionOpened
			e.w.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID}, &o)
			h := o.Session.Session
			op := e.op("tail")
			if release != nil {
				if op.State != "accepted" || op.Reason != "terminal_unknown" {
					t.Fatal(op)
				}
				release()
				if mode == "lease_held_submit" {
					checkReconcileBlocked(t, e, h, m.SelectionVersion)
				} else {
					er := e.w.wait(e.w.send(proto.MethodSessionResumePending, proto.SessionRef{Session: h}), nil)
					if er == nil || er.Reason != "reconciliation_required" {
						t.Fatal(er)
					}
				}
				e.await(t, "tail", "completed")
			}
			if mode == "missing" {
				if op.State != "accepted" || op.Reason != "terminal_unknown" {
					t.Fatal(op)
				}
				er := e.w.wait(e.w.send(proto.MethodSessionResumePending, proto.SessionRef{Session: h}), nil)
				if er == nil || er.Reason != "reconciliation_required" {
					t.Fatal(er)
				}
				checkReconcileBlocked(t, e, h, m.SelectionVersion)
				ackAndWaitForWritable(t, e, h)
			}
			if mode == "completed" && op.State != "completed" || mode == "ack_first" && op.State != "acknowledged" {
				t.Fatal(op)
			}
			if e.cxCount(t, "turn/start") != 1 {
				t.Fatal("reconciliation sent input")
			}
			e.submit(h, e.cx, "fresh", "after", m.SelectionVersion, "accepted")
			e.await(t, "fresh", "completed")
			if e.cxCount(t, "turn/start") != 2 {
				t.Fatal("unexpected native dispatch count")
			}
		})
	}
}
