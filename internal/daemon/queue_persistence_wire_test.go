//go:build linux

package daemon_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/require"
)

func TestRegistrationCommitReadback(t *testing.T) {
	e := refreshNoiseFixture(t)
	daemon.InstallReviewFault(e.s, "direct", "registration_commit")
	daemon.InstallReviewFault(e.s, "waiting", "registration_commit")
	m := e.warmPi(t, "warm", "first")
	h := m.Session
	e.submit(h, e.pi, "held", "/fixture-hold", "accepted")
	waiting := e.submitNext(h, "waiting", "still here")
	require.That(t, waiting.State == "failed" && waiting.Reason == "dispatch_fenced" && e.op("waiting") == waiting, waiting)
	require.That(t, e.submitNext(h, "waiting", "still here") == waiting && e.op("held").State == "accepted")
	e.settle(t)
	e.await(t, "held", "completed")
	require.That(t, e.submitNext(h, "waiting", "still here") == waiting)

	direct := e.submitNext(h, "direct", "no permit")
	require.That(t, direct.State == "failed" && direct.Reason == "dispatch_fenced", direct)
	require.That(t, e.submitNext(h, "direct", "no permit") == direct)
	e.requirePiInputs(t, "first", "/fixture-hold")
}

func TestDirectDispatchWriteFailure(t *testing.T) {
	for _, mode := range []string{"idle", "steer"} {
		t.Run(mode, func(t *testing.T) {
			e, h := warmRefreshFixture(t)
			want := []string{"first"}
			if mode == "steer" {
				e.submit(h, e.pi, "held", "/fixture-hold", "accepted")
				want = append(want, "/fixture-hold")
			}

			// Roll back the dispatch transaction after admission, before any native write.
			db, err := sql.Open("sqlite", filepath.Join(e.cfg.StateDir, "sessions", "index.sqlite")+"?mode=rw&_pragma=busy_timeout(2000)")
			require.NoError(t, err)
			defer db.Close()
			_, err = db.Exec(`CREATE TRIGGER reject_permit BEFORE UPDATE OF stage ON operations
				WHEN OLD.operation_id='head' AND OLD.stage='registered' AND NEW.stage='send_attempting'
				BEGIN SELECT RAISE(ABORT, 'fixture'); END`)
			require.NoError(t, err)
			denied := e.submitNext(h, "head", "second")
			require.That(t, denied.State == "failed" && denied.Reason == "dispatch_fenced" && e.op("head") == denied, denied)
			_, err = db.Exec("DROP TRIGGER reject_permit")
			require.NoError(t, err)
			if mode == "steer" {
				require.That(t, e.op("held").State == "accepted")
				e.settle(t)
				e.await(t, "held", "completed")
			}
			require.That(t, e.submitNext(h, "head", "second") == denied)
			e.requirePiInputs(t, want...)
			e.submitNext(h, "fresh", "third")
			e.await(t, "fresh", "completed")
			e.requirePiInputs(t, append(want, "third")...)
			require.That(t, e.op("head") == denied && len(e.w.snapshot(h).Meta.PendingOperations) == 0)
		})
	}
}
