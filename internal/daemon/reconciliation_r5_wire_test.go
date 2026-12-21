//go:build linux

package daemon_test

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestR5PiTailNeedsConsumedUser(t *testing.T) {
	for _, tc := range []struct {
		name, intent  string
		old, consumed bool
		terminal      int
		wantA, wantB  string
	}{
		{"legacy-queued-next", "next", true, false, 300, "completed", "failed"},
		{"queued-steer", "steer", false, false, 300, "completed", "failed"},
		{"queued-follow-up", "followUp", false, false, 300, "completed", "failed"},
		{"consumed-steer", "steer", false, true, 200, "completed", "completed"},
		{"terminal-precedes-user", "steer", false, true, 199, "failed", "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := queueEdgeFixture(t)
			m := e.warmPi(t, "A", "first")
			e.submit(m.Session, e.pi, "B", "/fixture-hold", m.SelectionVersion, "accepted")
			e.stop()
			// Rebuild the crash boundary offline. For legacy B there is no
			// dispatch row. For modern B registration predates A's user entry.
			db, err := sql.Open("sqlite", filepath.Join(e.cfg.StateDir, "sessions", "index.sqlite"))
			require.NoError(t, err)
			defer db.Close()
			exec := func(q string, args ...any) {
				t.Helper()
				_, err := db.Exec(q, args...)
				require.NoError(t, err)
			}
			exec("UPDATE operations SET stage='accepted', error_category='', created=50 WHERE operation_id IN ('A','B')")
			exec("UPDATE operations SET kind=? WHERE operation_id='B'", "submit:"+tc.intent)
			exec("UPDATE native_dispatch SET dispatched=100 WHERE operation_id='A'")
			if tc.old {
				exec("DELETE FROM native_dispatch WHERE operation_id='B'")
				exec("UPDATE operations SET created=200 WHERE operation_id='B'")
			} else {
				exec("UPDATE native_dispatch SET dispatched=200 WHERE operation_id='B'")
			}
			require.NoError(t, db.Close())
			f, err := os.OpenFile(m.File, os.O_WRONLY|os.O_APPEND, 0)
			require.NoError(t, err)
			// An off-branch user timestamp must not be mistaken for B.
			user := "r5-a"
			entries := `{"type":"message","id":"r5-a","parentId":null,"message":{"role":"user","timestamp":100}}
{"type":"message","id":"r5-b","parentId":"r5-a","timestamp":200,"message":{"role":"user"}}
`
			if tc.consumed {
				user = "r5-b"
			}
			_, err = fmt.Fprintf(f, "%s"+`{"type":"message","id":"r5-stop","parentId":%q,"message":{"role":"assistant","stopReason":"stop","timestamp":%d}}`+"\n", entries, user, tc.terminal)
			require.NoError(t, err)
			require.NoError(t, f.Close())
			restartEdge(t, &e)
			m = coldEdge(t, e, m.LogicalID)
			for id, want := range map[string]string{"A": tc.wantA, "B": tc.wantB} {
				op := e.op(id)
				require.Thatf(t, op.State == want && (want != "failed" || op.Reason == "interrupted"), "%s: %+v, want %s", id, op, want)
			}
			require.That(t, !m.QueuePaused && len(m.PendingOperations) == 0, m)
		})
	}
}

func TestControllerPiSteerDebtSingleTurnEndedR5(t *testing.T) {
	e, m := controllerPi(t)
	daemon.InstallAcceptedWriteFailure(e.s)
	e.submit(m.Session, e.pi, "original", "/controller-hold", m.SelectionVersion, "accepted")
	e.activePiMeta(m.Session)
	v := proto.SubmitParams{Session: m.Session, ExpectedSelectionVersion: &m.SelectionVersion, RouteID: e.pi, OperationID: "write-failure", Intent: "steer", Text: "steer once"}
	err := e.w.wait(e.w.send(proto.MethodSessionSubmit, v), nil)
	require.That(t, err != nil && err.Reason == "reconciliation_required", "expected accepted write debt", err)
	// Pi consumes the queued steer within the same turn. Neither the failed
	// receipt write nor the empty queue itself ends that turn.
	ref := e.piControlRef(t)
	e.w.until(m.Session, 2*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && slices.Equal(s.Meta.Steering, []string{v.Text})
	})
	e.control(t, ref, `{"type":"fixture_consume_steer"}`)
	e.w.until(m.Session, 2*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && len(s.Meta.Steering) == 0
	})
	require.That(t, e.op("original").State == "accepted" && e.op(v.OperationID).State != "completed", "settled before agent_settled")
	e.control(t, ref, `{"type":"agent_settled"}`)
	e.await(t, "original", "completed")
	e.await(t, "write-failure", "completed")
	_, inputs := e.piCalls(t)
	require.That(t, slices.Equal(inputs, []string{"/controller-hold", "steer once"}), "ledger retry must not resend", inputs)
}

func TestPiStartAfterAckBeforeReceiptRetry(t *testing.T) {
	e, m := controllerPi(t)
	daemon.InstallAcceptedWriteFailure(e.s)
	v := localInput(m, e.pi, "write-failure", "/controller-late-start")
	err := e.w.wait(e.w.send(proto.MethodSessionSubmit, v), nil)
	require.That(t, err != nil && err.Reason == "reconciliation_required", "expected unrecorded acceptance", err)
	pid, _ := e.piCalls(t)
	e.control(t, proto.SessionInfo{NativeID: strconv.Itoa(pid)},
		`{"type":"agent_start"}`,
		`{"type":"message_end","message":{"role":"user","content":"once"}}`,
		`{"type":"message_end","message":{"role":"assistant","content":"done","stopReason":"stop"}}`,
		`{"type":"agent_settled"}`)
	e.await(t, v.OperationID, "completed")
	_, inputs := e.piCalls(t)
	require.That(t, slices.Equal(inputs, []string{v.Text}), "receipt recovery resubmitted input", inputs)
	meta := e.w.snapshot(m.Session).Meta
	require.That(t, !meta.Busy && len(meta.PendingOperations) == 0, "settled run retained", meta.PendingOperations)
}

func TestR5SelectedDefaultPiNativeMutation(t *testing.T) {
	for _, byFile := range []bool{false, true} {
		t.Run(fmt.Sprintf("file=%t", byFile), func(t *testing.T) {
			e := queueEdgeFixture(t)
			var opened proto.SessionOpened
			// Select a route on an imported cold session; never start Pi.
			file := filepath.Join(e.agent, "sessions", "p", "native.jsonl")
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
			raw := fmt.Sprintf("{\"type\":\"session\",\"version\":3,\"id\":\"r5\",\"cwd\":%q}\n", e.root)
			require.NoError(t, os.WriteFile(file, []byte(raw), 0600))
			e.w.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: file}, &opened)
			m := e.w.snapshot(opened.Session.Session).Meta
			e.pick(m.Session, e.pi, m.SelectionVersion)
			rename := proto.SessionsRenameParams{Name: "scoped native"}
			del := proto.SessionsDeleteParams{}
			if byFile {
				rename.File, del.File = file, file
			} else {
				rename.LogicalID, del.LogicalID = m.LogicalID, m.LogicalID
			}
			e.connect(t).call(proto.MethodSessionsRename, rename, nil)
			if data, err := os.ReadFile(file); err != nil || !bytes.Contains(data, []byte(`"name":"scoped native"`)) {
				t.Fatal(string(data), err)
			}
			e.w.call(proto.MethodSessionsDelete, del, nil)
			_, err := os.Stat(file)
			require.That(t, os.IsNotExist(err), err)
		})
	}
}
