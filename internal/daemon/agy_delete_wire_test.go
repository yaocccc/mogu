//go:build unix

package daemon

import (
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
const agyCleanOnce = "conversations clean --dry-run " + agyDeleteID + "\nconversations clean --yes " + agyDeleteID + "\n"

// Only the synthetic HOME contains this executable and the post-clean DB.
const fakeAgyClean = `#!/bin/sh
set -eu
cd "${0%/*}"
[ "$PWD" = "$HOME" ] && [ "$AGY_CLI_DISABLE_AUTO_UPDATE" = true ] || exit 10
printf '%s\n' "$*" >> calls
case "$*" in
  'conversations clean --dry-run ` + agyDeleteID + `')
    printf '%s\n' 'Matched 1 conversation(s) to delete (480.0 KB on disk):
  ID                                    SIZE      MODIFIED    ROLE  TITLE
  ` + agyDeleteID + `  480.0 KB  2026-12-26  main  offline-check

Dry run only; no changes made.' ;;
  'conversations clean --yes ` + agyDeleteID + `')
    [ ! -e no-effect ] || exit 0
    /bin/rm .gemini/antigravity-cli/conversations/` + agyDeleteID + `.db
    /bin/cp empty.db .gemini/antigravity-cli/conversation_summaries.db
    [ ! -e lost-reply ] || exit 9 ;;
  *) exit 11 ;;
esac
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
// exercise all session operations through the same local WS endpoint as wire.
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
	for _, path := range []string{w.summary, filepath.Join(home, "empty.db")} {
		agyDeleteSQL(t, path, schema)
	}
	w.seedConversation(agyDeleteID, "")
	w.start()
	var list proto.SessionsListResult
	delay := time.Millisecond
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); {
		w.call(proto.MethodSessionsList, proto.SessionsListParams{}, &list)
		if len(list.Sessions) > 0 {
			break
		}
		time.Sleep(delay)
		delay = min(delay*2, 10*time.Millisecond)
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

func (w *agyDeleteWire) seedConversation(id, parent string) {
	w.t.Helper()
	agyDeleteSQL(w.t, filepath.Join(filepath.Dir(w.file), id+".db"), `CREATE TABLE trajectory_meta (cascade_id TEXT, source INTEGER);
		CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER, status INTEGER, step_payload BLOB, error_details BLOB);
		INSERT INTO trajectory_meta VALUES (?, 17)`, id)
	agyDeleteSQL(w.t, w.summary, `INSERT INTO conversation_summaries VALUES (?, '', ?, ?, '', 0, 0, 'antigravity-cli', 'offline-check', '', NULL)`,
		id, string(marshal([]string{"file://" + w.cfg.Cwd})), parent)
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
	require.Thatf(w.t, string(calls) == want, "clean calls: got %q, want %q", calls, want)
}

func (w *agyDeleteWire) requireLedger(deleted bool) {
	t := w.t
	t.Helper()
	row, err := w.server.index.GetSession(t.Context(), w.del.LogicalID)
	require.NoError(t, err)
	require.That(t, row.Native.Key.ID == agyDeleteID && row.Logical.Hidden == deleted && (row.Native.Availability == "deleted") == deleted, row)
}

func TestAgyDeletionRefusal(t *testing.T) {
	for _, tc := range []struct{ name, code, reason string }{
		{"missing", proto.CodeUnavailable, "hide_only"},
		{"stale", proto.CodeUnavailable, "delete_changed"},
		{"referenced", proto.CodeUnavailable, "delete_referenced"},
		{"busy", proto.CodeReadOnly, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := openAgyDeletion(t)
			del := w.del
			switch tc.name {
			case "missing":
				del.DeleteAll = ""
			case "stale":
				del.DeleteAll = "stale"
			case "referenced":
				w.seedConversation("3c587aa5-f234-4b1e-9d04-3a1f8c2b9e41", agyDeleteID)
			case "busy":
				agyDeleteSQL(t, w.summary, `UPDATE conversation_summaries SET not_fully_idle=1`)
				del.Force = true
			}
			failure := w.fails(tc.code, proto.MethodSessionsDelete, del)
			require.That(t, failure.Reason == tc.reason, failure)
			w.requireCalls("")
			w.requireLedger(false)
			_, err := os.Stat(w.file)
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
