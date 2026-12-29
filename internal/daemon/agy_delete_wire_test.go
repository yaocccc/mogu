//go:build unix

package daemon

import (
	"bytes"
	"context"
	"database/sql"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestAgyDeletionFactory(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	root := filepath.Join(home, ".gemini", "antigravity-cli")
	bin := filepath.Join(home, "fake")
	require.NoError(t, os.MkdirAll(root, 0700))
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0700))
	factory, ok := backend.Lookup("agy")
	require.That(t, ok, "missing factory")
	instance, err := factory.Configure(backend.Options{Bin: bin, Root: root})
	require.NoError(t, err)
	d := instance.Driver
	owner := deletionStore(d)
	require.That(t, owner != nil && fileStore(d) == nil, "expected native clean only")
	key := driver.NativeKey{Kind: factory.Kind, Namespace: d.Namespace(), ID: "0f6f107f-c720-4c9a-8e12-7d4b1f9a2c08"}
	require.That(t, owner.OwnsDeletionKey(key), "missing exact authority")
	wrapped := struct {
		driver.Driver
		nativeDeleter
	}{d, owner}
	require.That(t, deletionStore(wrapped) == nil, "promoted methods granted deletion authority")
}

const agyDeleteID = "ae0c4e29-f0a8-48f7-9870-e748da11e41c"
const agyResidentID = "3c587aa5-f234-4b1e-9d04-3a1f8c2b9e41"
const agyCleanOnce = "conversations clean --yes " + agyDeleteID + "\n"

// Only the synthetic HOME contains this executable and the post-clean DB.
const fakeAgyClean = `#!/bin/sh
set -eu
cd "${0%/*}"
[ "$PWD" = "$HOME" ] && [ "$AGY_CLI_DISABLE_AUTO_UPDATE" = true ] || exit 10
if [ "${1-}" = acp ]; then
  echo acp >> calls
  exec python3 -c '
import json, sys
for line in sys.stdin:
    req = json.loads(line)
    method = req["method"]
    if method == "initialize":
        result = {"protocolVersion": 1, "agentCapabilities": {"sessionCapabilities": {"resume": {}, "close": {}}}}
    elif method == "session/resume" and req["params"]["sessionId"] == "` + agyResidentID + `":
        result = {"sessionId": req["params"]["sessionId"]}
    elif method == "session/close":
        result = {}
    else:
        sys.exit(11)
    print(json.dumps({"jsonrpc": "2.0", "id": req["id"], "result": result}), flush=True)
'
fi
printf '%s\n' "$*" >> calls
[ "$#" = 4 ] && [ "$*" = 'conversations clean --yes ` + agyDeleteID + `' ] || exit 11
if [ -e not-found ]; then
  printf 'Error: conversation "%s" not found\n' "$4" >&2
  exit 1
fi
if [ ! -e no-effect ]; then
  /bin/rm .gemini/antigravity-cli/conversations/"$4".db
  /bin/cp after.db .gemini/antigravity-cli/conversation_summaries.db
  [ ! -e lost-reply ] || exit 9
fi
printf '%s\n' 'Deleted 1 conversation(s), reclaimed 24.0 KB.'
`

func agyDeleteSQL(t *testing.T, path, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = db.Exec(query, args...)
	require.NoError(t, db.Close())
	require.NoError(t, err)
}

// Keep the package-private authority check above and inspect the real ledger;
// exercise deletion through the same local WS endpoint as wire.
type agyDeleteWire struct {
	t             *testing.T
	cfg           Config
	server        *Server
	stop          func()
	ws            *client.Client
	file, summary string
	del           proto.SessionsDeleteParams
}

func openAgyDeletion(t *testing.T) *agyDeleteWire {
	t.Helper()
	// Keep the Unix socket path short even under long subtest names.
	dir, err := os.MkdirTemp("", "agy-clean-")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	home, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".gemini", "antigravity-cli")
	bin := filepath.Join(home, "fake-clean")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "conversations"), 0700))
	require.NoError(t, os.WriteFile(bin, []byte(fakeAgyClean), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "calls"), nil, 0600))
	w := &agyDeleteWire{
		t: t, file: filepath.Join(root, "conversations", agyDeleteID+".db"),
		summary: filepath.Join(root, "conversation_summaries.db"),
		cfg: Config{
			Token: "secret", Cwd: home, StateDir: filepath.Join(home, "state"), NoPlanUsage: true,
			BackendConfigs: []BackendConfig{{ID: "agy", Driver: "agy", Enabled: true, Bin: bin, Root: root}},
		},
	}
	const schema = `PRAGMA journal_mode=WAL; CREATE TABLE conversation_summaries (
		conversation_id TEXT PRIMARY KEY, source TEXT, workspace_uris TEXT, parent_conversation_id TEXT,
		spawner_conversation_id TEXT, non_top_level INTEGER, not_fully_idle INTEGER, app_data_dir TEXT,
		title TEXT, preview TEXT, raw_summary BLOB);`
	for _, path := range []string{w.summary, filepath.Join(home, "after.db")} {
		agyDeleteSQL(t, path, schema)
	}
	w.seedConversation(agyDeleteID, w.summary)
	w.start()
	var list proto.SessionsListResult
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); {
		w.call(proto.MethodSessionsList, proto.SessionsListParams{}, &list)
		if len(list.Sessions) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	require.That(t, len(list.Sessions) == 1, list)
	row := list.Sessions[0]
	require.That(t, row.NativeID == agyDeleteID && row.LogicalID != "" && row.DeleteAll != "" && !row.NativeDelete && row.File == "", row)
	var opened proto.SessionOpened
	w.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: row.LogicalID}, &opened)
	m := opened.Session
	require.That(t, m.Session != "" && m.LogicalID == row.LogicalID && m.DeleteAll == row.DeleteAll && !m.NativeDelete && m.File == "", m)
	w.del = proto.SessionsDeleteParams{LogicalID: m.LogicalID, DeleteAll: m.DeleteAll}
	return w
}

func (w *agyDeleteWire) seedConversation(id string, summaries ...string) {
	w.t.Helper()
	agyDeleteSQL(w.t, filepath.Join(filepath.Dir(w.file), id+".db"), `CREATE TABLE trajectory_meta (cascade_id TEXT, source INTEGER);
		CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER, status INTEGER, step_payload BLOB, error_details BLOB);
		INSERT INTO trajectory_meta VALUES (?, 17)`, id)
	for _, path := range summaries {
		agyDeleteSQL(w.t, path, `INSERT INTO conversation_summaries VALUES (?, '', ?, '', '', 0, 0, 'antigravity-cli', 'offline-check', '', NULL)`,
			id, string(marshal([]string{"file://" + w.cfg.Cwd})))
	}
}

func (w *agyDeleteWire) start() {
	t := w.t
	t.Helper()
	s, err := New(w.cfg)
	require.NoError(t, err)
	w.server = s
	h := &http.Server{Handler: s.LocalHandler()}
	w.stop = sync.OnceFunc(func() {
		require.NoError(t, h.Close())
		require.NoError(t, s.Close())
	})
	t.Cleanup(w.stop)
	l, err := net.Listen("unix", filepath.Join(w.cfg.Cwd, "ws"))
	require.NoError(t, err)
	go h.Serve(l)
	w.connect()
}

func (w *agyDeleteWire) connect() {
	t := w.t
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	ws, err := client.DialLocal(ctx, "ws://localhost"+proto.WSPath, w.cfg.Token, filepath.Join(w.cfg.Cwd, "ws"))
	require.NoError(t, err)
	t.Cleanup(ws.Close)
	w.ws = ws
}

func (w *agyDeleteWire) call(method string, params, result any) {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(w.t.Context(), 8*time.Second)
	defer cancel()
	require.NoError(w.t, w.ws.Call(ctx, method, params, result))
}

func (w *agyDeleteWire) fails(code, method string, params any) *proto.Error {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(w.t.Context(), 8*time.Second)
	defer cancel()
	err := w.ws.Call(ctx, method, params, nil)
	failure, ok := err.(*proto.Error)
	require.That(w.t, ok, method, err)
	require.Thatf(w.t, failure.Code == code, "%s: got %s/%s (%s), want %s", method, failure.Code, failure.Reason, failure.Message, code)
	return failure
}

func (w *agyDeleteWire) requireCalls(want string) {
	w.t.Helper()
	calls, err := os.ReadFile(filepath.Join(w.cfg.Cwd, "calls"))
	require.NoError(w.t, err)
	require.Thatf(w.t, string(calls) == want, "agy calls: got %q, want %q", calls, want)
}

func (w *agyDeleteWire) requireLedger(deleted bool) {
	t := w.t
	t.Helper()
	row, err := w.server.index.GetSession(t.Context(), w.del.LogicalID)
	require.NoError(t, err)
	require.That(t, row.Native.Key.ID == agyDeleteID && row.Logical.Hidden == deleted && (row.Native.Availability == "deleted") == deleted, row)
}

func TestAgyDeletionRefusal(t *testing.T) {
	for _, tc := range []struct{ name, confirmation, reason string }{
		{"missing", "", "hide_only"},
		{"stale", "stale", "delete_changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := openAgyDeletion(t)
			del := w.del
			del.DeleteAll = tc.confirmation
			failure := w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, del)
			require.That(t, failure.Reason == tc.reason, failure)
			w.requireCalls("")
			w.requireLedger(false)
			_, err := os.Stat(w.file)
			require.NoError(t, err)
		})
	}
}

func TestAgyDeletionNativeNotFound(t *testing.T) {
	w := openAgyDeletion(t)
	require.NoError(t, os.WriteFile(filepath.Join(w.cfg.Cwd, "not-found"), nil, 0600))
	failure := w.fails(proto.CodeBackend, proto.MethodSessionsDelete, w.del)
	require.That(t, failure.Message == "agy conversation not found" && failure.Reason == "", failure)
	w.requireCalls(agyCleanOnce)
	w.requireLedger(false)
	_, err := os.Stat(w.file)
	require.NoError(t, err)
}

func TestAgyDeletionColdTarget(t *testing.T) {
	w := openAgyDeletion(t)
	agyDeleteSQL(t, w.summary, `UPDATE conversation_summaries SET not_fully_idle=1`)
	w.call(proto.MethodSessionsDelete, w.del, nil)
	w.requireCalls(agyCleanOnce)
	w.requireLedger(true)
}

func TestAgyDeletionWithIdleWriter(t *testing.T) {
	w := openAgyDeletion(t)
	w.seedConversation(agyResidentID, w.summary, filepath.Join(w.cfg.Cwd, "after.db"))
	instance, err := w.server.backends.Writer("agy")
	require.NoError(t, err)
	key := driver.NativeKey{Kind: instance.Kind, Namespace: instance.Driver.Namespace(), ID: agyResidentID}
	b, err := instance.Driver.Open(t.Context(), driver.OpenRequest{Resume: &key, CWD: w.cfg.Cwd})
	require.NoError(t, err)
	defer func() { require.NoError(t, b.Close()) }()
	file := filepath.Join(filepath.Dir(w.file), key.ID+".db")
	before, err := os.ReadFile(file)
	require.NoError(t, err)
	checkIdle := func() {
		t.Helper()
		idle, err := b.(driver.IdleChecker).ConfirmIdle(t.Context())
		require.NoError(t, err)
		require.That(t, idle, "resident writer not foreground idle")
		idle, err = b.(driver.BackgroundIdleChecker).BackgroundIdle(t.Context())
		require.NoError(t, err)
		require.That(t, idle, "resident writer not background idle")
	}
	checkIdle()
	w.requireCalls("acp\n")
	w.call(proto.MethodSessionsDelete, w.del, nil)
	w.requireCalls("acp\n" + agyCleanOnce)
	w.requireLedger(true)
	checkIdle()
	after, err := os.ReadFile(file)
	require.NoError(t, err)
	require.That(t, bytes.Equal(before, after), "resident conversation changed")
}

func TestAgyDeletionColdSubagent(t *testing.T) {
	for _, state := range []string{"replaced", "appeared", "missing", "stale handle"} {
		t.Run(state, func(t *testing.T) {
			w := openAgyDeletion(t)
			ctx, idx := t.Context(), w.server.index
			parent, err := idx.GetSession(ctx, w.del.LogicalID)
			require.NoError(t, err)
			key := parent.Native.Key
			key.ID = agyResidentID
			_, err = idx.BeginCreate(ctx, catalog.Intent{
				OperationID: "child", DelegatedBy: parent.ID, Instance: "agy",
				Kind: key.Kind, Namespace: key.Namespace, CWD: w.cfg.Cwd,
			})
			require.NoError(t, err)
			child, err := idx.CommitCreate(ctx, "child", "agy", driver.Metadata{Key: key, CWD: w.cfg.Cwd})
			require.NoError(t, err)
			file := filepath.Join(filepath.Dir(w.file), key.ID+".db")
			if state == "replaced" {
				w.seedConversation(key.ID, w.summary)
			} else {
				require.NoError(t, idx.Hide(ctx, child.ID, true))
			}
			if state == "stale handle" {
				// Both group requests see the new DB, but the open parent did not.
				require.NoError(t, os.Rename(w.file, w.file+".old"))
				w.seedConversation(agyDeleteID)
			}

			del := w.del
			var preview proto.SessionsDeletePreviewResult
			w.call(proto.MethodSessionsDeletePreview, del, &preview)
			require.That(t, preview.SubagentCount == 1 && preview.DeleteSubagents != "", preview)
			del.DeleteSubagents = preview.DeleteSubagents
			switch state {
			case "replaced":
				require.NoError(t, os.Rename(file, file+".old"))
				w.seedConversation(key.ID)
			case "appeared":
				w.seedConversation(key.ID)
			case "missing":
				w.call(proto.MethodSessionsDelete, del, nil)
				w.requireCalls(agyCleanOnce)
				w.requireLedger(true)
				return
			case "stale handle":
				file = w.file
			}
			failure := w.fails(proto.CodeConflict, proto.MethodSessionsDelete, del)
			require.That(t, failure.Reason == "subagents_changed", failure)
			w.requireCalls("")
			w.requireLedger(false)
			_, err = os.Stat(file)
			require.NoError(t, err)
		})
	}
}

func TestAgyDeletionSelection(t *testing.T) {
	w := openAgyDeletion(t)
	// Byte-identical replacement, same cascade ID and workspace, different inode.
	data, err := os.ReadFile(w.file)
	require.NoError(t, err)
	replacement := filepath.Join(w.cfg.Cwd, "replacement.db")
	require.NoError(t, os.WriteFile(replacement, data, 0600))
	newDB, err := os.Stat(replacement)
	require.NoError(t, err)
	require.NoError(t, os.Rename(replacement, w.file))
	// The token is still valid. The backend rejects the physical selection
	// with its ownership error, not a stale-confirmation error.
	failure := w.fails(proto.CodeBackend, proto.MethodSessionsDelete, w.del)
	require.That(t, failure.Message == "agy native storage ownership not verified", failure)
	w.requireCalls("")
	w.requireLedger(false)
	current, err := os.Stat(w.file)
	require.NoError(t, err)
	require.That(t, os.SameFile(newDB, current), "replacement DB changed")
}

// Seed a completed submission without starting a writer.
func (w *agyDeleteWire) seedReceipt() proto.OperationStatus {
	t, idx := w.t, w.server.index
	t.Helper()
	ctx := t.Context()
	op := catalog.Operation{ID: "prior-submit", LogicalID: w.del.LogicalID, Route: "route", Intent: "next"}
	_, fresh, err := idx.RegisterOperation(ctx, op, []byte("once"))
	require.That(t, fresh && err == nil, err)
	_, err = idx.AdvanceOperation(ctx, op.ID, "registered", "send_attempting", "", "")
	require.NoError(t, err)
	_, err = idx.AdvanceOperation(ctx, op.ID, "send_attempting", "accepted", "receipt", "")
	require.NoError(t, err)
	_, err = idx.AdvanceOperation(ctx, op.ID, "accepted", "completed", "", "")
	require.NoError(t, err)
	var got proto.OperationStatus
	w.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: op.ID}, &got)
	require.That(t, got.OperationID == op.ID && got.State == "completed" && got.LogicalID == op.LogicalID && got.NativeReceipt == "receipt", got)
	return got
}

func TestAgyDeletionArchivedMissing(t *testing.T) {
	for _, residual := range []string{"summary", "upload"} {
		t.Run(residual, func(t *testing.T) {
			w := openAgyDeletion(t)
			before := w.seedReceipt()
			del := proto.SessionsDeleteParams{ArchivedID: w.del.LogicalID, DeleteAll: w.del.DeleteAll}
			w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: del.ArchivedID}, nil)
			require.NoError(t, os.Remove(w.file))
			uploads := filepath.Join(filepath.Dir(w.summary), "brain", agyDeleteID, ".user_uploaded")
			if residual == "upload" {
				agyDeleteSQL(t, w.summary, `DELETE FROM conversation_summaries`)
				require.NoError(t, os.MkdirAll(uploads, 0700))
				require.NoError(t, os.WriteFile(filepath.Join(uploads, "private.png"), []byte("private"), 0600))
			}

			// A restarted daemon cannot rely on an old handle or in-memory fence.
			w.ws.Close()
			w.stop()
			w.start()
			var archived proto.SessionsListResult
			w.call(proto.MethodSessionsList, proto.SessionsListParams{Hidden: true}, &archived)
			require.That(t, len(archived.Sessions) == 1 && archived.Sessions[0].LogicalID == del.ArchivedID, archived)
			del.DeleteAll = archived.Sessions[0].DeleteAll
			failure := w.fails(proto.CodeBackend, proto.MethodSessionsDelete, del)
			require.That(t, failure.Reason == "", failure)
			w.requireCalls("")
			row, err := w.server.index.GetSession(t.Context(), del.ArchivedID)
			require.NoError(t, err)
			require.That(t, row.Logical.Hidden && row.Native.Availability != "deleted", row.Native.Availability)
			for _, secret := range []string{"/", agyDeleteID, "offline-check", "private", ".user_uploaded", "conversation_summaries"} {
				require.That(t, !bytes.Contains(marshal(failure), []byte(secret)), "leaked storage details")
			}

			if residual == "upload" {
				require.NoError(t, os.RemoveAll(uploads))
			} else {
				agyDeleteSQL(t, w.summary, `DELETE FROM conversation_summaries`)
			}
			w.call(proto.MethodSessionsDelete, del, nil)
			w.requireCalls("")
			w.requireLedger(true)
			var list proto.SessionsListResult
			w.call(proto.MethodSessionsList, proto.SessionsListParams{Hidden: true}, &list)
			require.That(t, len(list.Sessions) == 0, list)
			var got proto.OperationStatus
			w.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: before.OperationID}, &got)
			require.That(t, got == before, got, before)
		})
	}
}

func TestAgyDeletionLedger(t *testing.T) {
	for _, outcome := range []string{"confirmed", "lost-reply", "no-effect"} {
		t.Run(outcome, func(t *testing.T) {
			w := openAgyDeletion(t)
			before := w.seedReceipt()
			w.requireCalls("")
			confirmed := outcome == "confirmed"
			if confirmed {
				w.call(proto.MethodSessionsDelete, w.del, nil)
			} else {
				// Neither disappearance after a nonzero exit nor a successful
				// exit with the DB still present proves a deletion.
				require.NoError(t, os.WriteFile(filepath.Join(w.cfg.Cwd, outcome), nil, 0600))
				failure := w.fails(proto.CodeUnavailable, proto.MethodSessionsDelete, w.del)
				require.That(t, failure.Reason == "delete_unknown", failure)
			}
			_, err := os.Stat(w.file)
			if outcome == "no-effect" {
				require.NoError(t, err)
			} else {
				require.That(t, os.IsNotExist(err), err)
			}
			w.requireCalls(agyCleanOnce)
			w.requireLedger(confirmed)
			check := func() {
				t.Helper()
				w.requireLedger(confirmed)
				var got proto.OperationStatus
				w.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: before.OperationID}, &got)
				require.That(t, got == before, got, before)
				if confirmed {
					for _, hidden := range []bool{false, true} {
						var list proto.SessionsListResult
						w.call(proto.MethodSessionsList, proto.SessionsListParams{Hidden: hidden}, &list)
						require.That(t, len(list.Sessions) == 0, list)
					}
					w.fails(proto.CodeNotFound, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: w.del.LogicalID})
					w.fails(proto.CodeNotFound, proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: w.del.LogicalID})
				}
				w.requireCalls(agyCleanOnce)
			}
			w.ws.Close()
			w.connect()
			check()
			w.ws.Close()
			w.stop()
			w.start()
			check()
		})
	}
}
