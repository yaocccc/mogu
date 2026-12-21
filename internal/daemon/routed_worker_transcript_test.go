//go:build linux

package daemon_test

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func workerReaders(t *testing.T) (fixture, *wire, *wire, proto.SessionInfo) {
	t.Helper()
	t.Setenv("MOGU_TEST_BRIDGE", "worker")
	f := childRecordingFixture(t)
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
	result, err := db.ExecContext(t.Context(), "UPDATE native_sessions SET instance='other' WHERE logical_id=? AND driver='pi' AND instance<>'other'", logicalID)
	require.NoError(t, err)
	n, err := result.RowsAffected()
	require.That(t, err == nil && n == 1, n, err)
}

func TestMultiBackendWorkerReadBinding(t *testing.T) {
	f, writer, w, i := workerReaders(t)
	meta := w.snapshot(i.Session).Meta
	writer.turn(i, "/mogu-worker")
	tool := workerToolID(t, w, i.Session)
	models := callResult[proto.ModelsResult](w, proto.MethodSessionModels, proto.SessionRef{Session: i.Session})
	var pick proto.SelectionResult
	for _, route := range models.Routes {
		if route.Model == "fixture-second" {
			w.call(proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: i.Session, RouteID: route.RouteID, Thinking: "high", ExpectedSelectionVersion: &meta.SelectionVersion}, &pick)
		}
	}
	require.That(t, pick.SelectionVersion != 0, "fixture did not offer second route and high before switching")
	ref := proto.WorkerTranscriptParams{Session: i.Session, ToolID: tool, Task: task(1), BindingEpoch: &meta.BindingEpoch}
	// Submitting a turn does not grant the writer a read subscription.
	writer.transcriptFails(proto.CodeUnavailable, "binding_changed", ref)
	v, err := w.transcript(ref)
	require.Thatf(t, err == nil && strings.Contains(stringify(v.Items), "WORKER_CHILD_DONE 2"), "current routed reader: %v: %+v", err, v)
	stale := meta.BindingEpoch + 1
	bad := ref
	bad.BindingEpoch = &stale
	w.transcriptFails(proto.CodeUnavailable, "binding_changed", bad)
	bad = ref
	bad.ToolID = "bogus"
	w.transcriptFails(proto.CodeNotFound, "", bad)
	w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: i.Session}, nil)
	w.transcriptFails(proto.CodeUnavailable, "binding_changed", ref)
	w.snapshot(i.Session)
	// Neither the cached recording nor its revision grants access after a change of owner.
	reassignPiOwner(t, f, i.LogicalID)
	ref.Revision = v.Revision
	w.transcriptFails(proto.CodeUnavailable, "logical_session_required", ref)
	n := transcriptReads(t, f.root, tDone)
	require.Thatf(t, n == 1, "native bridge reads %d, want 1", n)
}

// Admission is not a capability token: recheck before returning a delayed
// native reply, even when the same process is still running.
func TestMultiBackendWorkerLateRead(t *testing.T) {
	f, writer, w, i := workerReaders(t)
	release := holdTranscriptReply(t, f)
	epoch := w.snapshot(i.Session).Meta.BindingEpoch
	writer.turn(i, "/mogu-worker-broken")
	workerToolID(t, w, i.Session)
	id := w.send(proto.MethodSessionWorkerTranscript, proto.WorkerTranscriptParams{Session: i.Session, ID: tSlow, BindingEpoch: &epoch})
	waitFor(t, 2*time.Second, "native read", func() bool { return transcriptReads(t, f.root, tSlow) == 1 })
	w.call(proto.MethodSessionsHide, proto.SessionsRenameParams{LogicalID: i.LogicalID}, nil)
	release()
	var body proto.WorkerTranscript
	err := w.wait(id, &body)
	require.Thatf(t, err != nil && err.Reason == "logical_session_required" && len(body.Items) == 0, "late reply: %+v %v", body, err)
}

func TestMultiBackendWorkerReadReopened(t *testing.T) {
	f, writer, w, i := workerReaders(t)
	before := w.snapshot(i.Session).Meta.BindingEpoch
	op := writer.turn(i, "/mogu-worker")
	tool := workerToolID(t, w, i.Session)
	ref := proto.WorkerTranscriptParams{Session: i.Session, ToolID: tool, Task: task(1)}
	v, e := w.transcript(ref)
	require.Thatf(t, e == nil && v.ID == tDone, "initial read %v %v", v, e)
	writer.waitCompleted(t, &op, op.OperationID, 3*time.Second, "settle the worker turn before close")
	writer.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: i.Session, Force: true}, nil)
	writer.turn(i, "reopen same Pi")
	after := w.snapshot(i.Session).Meta.BindingEpoch
	require.That(t, before != after, "writer reopened without a new epoch")
	w.transcriptFails(proto.CodeUnavailable, "binding_changed", ref)
	ref.BindingEpoch = &before
	w.transcriptFails(proto.CodeUnavailable, "binding_changed", ref)
	// Even echoing the new epoch cannot authorize an item recovered from disk.
	ref.BindingEpoch = &after
	w.transcriptFails(proto.CodeNotFound, "", ref)
	n := transcriptReads(t, f.root, tDone)
	require.Thatf(t, n == 1, "old tool reached replacement bridge: %d", n)
}

func TestMultiBackendFixtureColdForkMetadata(t *testing.T) {
	f, writer, w, i := workerReaders(t)
	cmd := submitParams(i, "/mogu-fork")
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
