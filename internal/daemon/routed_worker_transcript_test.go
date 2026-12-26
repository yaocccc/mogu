//go:build linux

package daemon_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func workerReaders(t *testing.T) (fixture, *wire, *wire, proto.SessionInfo) {
	t.Helper()
	cfg := recoveryPiConfig(t)
	daemon.EnableWorkerUsageExample(t, &cfg)
	f, _ := recoveryDaemon(t, cfg)
	writer, w := f.connect(t), f.connect(t)
	i := writer.create()
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: i.LogicalID})
	require.That(t, opened.Session.Session == i.Session)
	return f, writer, w, opened.Session
}

// Simulate an external change of the owning instance with the same native
// key. Availability alone does not revoke a file-backed Pi reader's alias.
func reassignPiOwner(t *testing.T, f fixture, logicalID string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(f.root, "state", "sessions", "index.sqlite")+"?mode=rw&_pragma=busy_timeout(2000)")
	require.NoError(t, err)
	defer db.Close()
	result, err := db.ExecContext(t.Context(), "UPDATE sessions SET instance='other' WHERE logical_id=? AND driver='pi' AND instance<>'other'", logicalID)
	require.NoError(t, err)
	n, err := result.RowsAffected()
	require.That(t, err == nil && n == 1, n, err)
}

func TestMultiBackendFixtureColdForkMetadata(t *testing.T) {
	t.Parallel()
	f, writer, w, i := workerReaders(t)
	cmd := w.submitParams(i, "/mogu-fork")
	op := callResult[proto.OperationStatus](writer, proto.MethodSessionSubmit, cmd)
	require.That(t, op.OperationID == cmd.OperationID && op.State == "completed", op)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		rows := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Cwd: f.root, Refresh: true})
		for _, r := range rows.Sessions {
			if strings.HasSuffix(r.File, "-FORKED_CHILD.jsonl") && r.ParentLogicalID == i.LogicalID {
				require.Thatf(t, r.FirstMessage == "" && r.Session == "" && starts(t, f.root) == 1, "enumeration loaded child: %+v", r)
				child := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: r.LogicalID})
				require.Thatf(t, child.Session.Name == "FORKED_CHILD" && child.Session.ParentLogicalID == i.LogicalID && starts(t, f.root) == 1, "cold open did not confirm native metadata: %+v", child.Session)
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("cold child lacks verified parent or its named locator")
}
