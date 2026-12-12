//go:build linux

package daemon_test

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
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
			m := openEdgePi(e)
			e.submit(m.Session, e.pi, "A", "first", m.SelectionVersion, "accepted")
			e.await(t, "A", "completed")
			e.submit(m.Session, e.pi, "B", "/fixture-hold", m.SelectionVersion, "accepted")
			e.stop()
			// Rebuild the crash boundary offline. For legacy B there is no
			// dispatch row. For modern B registration predates A's user entry.
			db, err := sql.Open("sqlite", filepath.Join(e.cfg.StateDir, "sessions", "index.sqlite"))
			require.NoError(t, err)
			defer db.Close()
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := db.Exec(q, args...); err != nil {
					t.Fatal(err)
				}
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
			if m.QueuePaused || len(m.PendingOperations) > 0 {
				t.Fatal(m)
			}
		})
	}
}

func TestR5ExternalWriterStillReported(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_STATE_HOME", root)
	file := filepath.Join(root, "native.jsonl")
	require.NoError(t, os.WriteFile(file, nil, 0600))
	release := externalLease(t, root, file)
	if status, err := rpc.ProbeSession(root, file); err != nil || !status.Busy || status.OwnerPID == os.Getpid() {
		t.Fatal(status, err)
	}
	release()
	if status, err := rpc.ProbeSession(root, file); err != nil || status.Busy {
		t.Fatal(status, err)
	}
}

func TestR5SelectedDefaultPiNativeMutation(t *testing.T) {
	for _, byFile := range []bool{false, true} {
		t.Run(fmt.Sprintf("file=%t", byFile), func(t *testing.T) {
			e := queueEdgeFixture(t)
			var opened proto.SessionOpened
			old := e.connect(t)
			// Select a route on an imported cold session; never start Pi.
			file := filepath.Join(e.cfg.AgentDir, "sessions", "p", "native.jsonl")
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
			raw := fmt.Sprintf("{\"type\":\"session\",\"version\":3,\"id\":\"r5\",\"cwd\":%q}\n", e.root)
			require.NoError(t, os.WriteFile(file, []byte(raw), 0600))
			e.w.call(proto.MethodSessionOpen, proto.SessionOpenParams{File: file}, &opened)
			m := e.w.snapshot(opened.Session.Session).Meta
			e.pick(m.Session, e.pi, m.SelectionVersion)
			old.fails(proto.CodeUnavailable, proto.MethodSessionsRename, proto.SessionsRenameParams{File: file, Name: "denied"})
			old.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, proto.SessionsDeleteParams{File: file, Force: true})
			rename := proto.SessionsRenameParams{Name: "scoped native"}
			del := proto.SessionsDeleteParams{}
			if byFile {
				rename.File, del.File = file, file
			} else {
				rename.LogicalID, del.LogicalID = m.LogicalID, m.LogicalID
			}
			release := externalLease(t, e.cfg.AgentDir, file)
			if err := e.w.wait(e.w.send(proto.MethodSessionsRename, rename), nil); err == nil {
				t.Fatal("external writer bypassed")
			}
			release()
			e.w.call(proto.MethodSessionsRename, rename, nil)
			if data, err := os.ReadFile(file); err != nil || !bytes.Contains(data, []byte(`"name":"scoped native"`)) {
				t.Fatal(string(data), err)
			}
			e.w.call(proto.MethodSessionsDelete, del, nil)
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Fatal(err)
			}
		})
	}
}
