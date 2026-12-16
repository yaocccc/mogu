//go:build linux

package daemon_test

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestQueueDispatchWriteFailure(t *testing.T) {
	for _, action := range []string{"cancel", "resume"} {
		t.Run(action, func(t *testing.T) {
			e, h, v := warmRefreshFixture(t)
			e.submit(h, e.pi, "held", "/fixture-hold", v, "accepted")
			head := e.submitNext(h, "head", "second", v)
			tail := e.submitNext(h, "tail", "third", v)
			require.That(t, head.State == "queued" && tail.State == "queued", head, tail)

			// Roll back the dispatch transaction after admission, before any native write.
			db, err := sql.Open("sqlite", filepath.Join(e.cfg.StateDir, "sessions", "index.sqlite")+"?mode=rw&_pragma=busy_timeout(2000)")
			require.NoError(t, err)
			defer db.Close()
			_, err = db.Exec(`CREATE TRIGGER reject_permit BEFORE UPDATE OF stage ON operations
				WHEN OLD.operation_id='head' AND OLD.stage='queued' AND NEW.stage='send_attempting'
				BEGIN SELECT RAISE(ABORT, 'fixture'); END`)
			require.NoError(t, err)
			e.settle(t)
			meta := e.w.until(h, 5*time.Second, func(s proto.Snapshot) bool { return s.Meta.QueuePaused }).Meta
			require.That(t, slices.Equal(meta.PendingOperations, []proto.OperationStatus{head, tail}), meta.PendingOperations)
			require.That(t, meta.QueuedPreviews["head"].Text == "second" && meta.QueuedPreviews["tail"].Text == "third", meta.QueuedPreviews)
			require.That(t, e.op("head") == head && e.op("tail") == tail, "durable receipts changed")
			_, err = db.Exec("DROP TRIGGER reject_permit")
			require.NoError(t, err)

			want := []string{"first", "/fixture-hold"}
			if action == "cancel" {
				e.w.call(proto.MethodSessionCancelPending, proto.OperationRef{Session: h, OperationID: "head"}, nil)
				require.That(t, e.op("head").State == "cancelled", "head not cancelled")
			}
			_, calls := e.piCalls(t)
			require.That(t, slices.Equal(calls, want) && e.op("tail") == tail, "sent before resume", calls)
			e.w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: h}, nil)
			if action == "resume" {
				e.await(t, "head", "completed")
				want = append(want, "second")
			}
			e.await(t, "tail", "completed")
			_, calls = e.piCalls(t)
			require.That(t, slices.Equal(calls, append(want, "third")), calls)
			meta = e.w.snapshot(h).Meta
			require.That(t, !meta.QueuePaused && len(meta.PendingOperations) == 0 && len(meta.QueuedPreviews) == 0, meta)
		})
	}
}
