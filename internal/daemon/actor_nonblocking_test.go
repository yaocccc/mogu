package daemon_test

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// slowExitPi is the fixture Pi behind a launcher that outlives it. The
// launcher stays within the runtime's exit grace, so a close waits for it
// and still ends cleanly.
func slowExitPi(t *testing.T, linger time.Duration) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "slow-exit-pi")
	script := fmt.Sprintf("#!/bin/sh\n'%s' \"$@\"\nsleep %.1f\n", fixtureScript(t, fakeRPCScript), linger.Seconds())
	require.NoError(t, os.WriteFile(bin, []byte(script), 0700))
	return bin
}

// A connection has one dispatcher. A session actor that waits for its Pi to
// exit stops taking frames, so the next frame for it used to hold every
// later frame of the connection, including those for other sessions.
func TestSlowPiExitKeepsOtherSessionsResponsive(t *testing.T) {
	t.Parallel()
	f := setupPi(t, 0, slowExitPi(t, 200*time.Millisecond))
	w := f.connect(t)
	a, b := w.create(), w.create()
	w.snapshot(a.Session)
	closing := w.send(proto.MethodSessionClose, proto.SessionCloseParams{Session: a.Session})
	for {
		p := readWireEvent[proto.Patch](w, proto.EventSessionPatch)
		if p.Session == a.Session && p.Meta != nil && p.Meta.Phase == proto.PhaseStopping {
			break
		}
	}
	// The model catalog can be read cold. A submit needs a live Pi.
	q := w.submitParams(a, "after close")
	behind := w.send(proto.MethodSessionSubmit, q)
	var other proto.Snapshot
	w.mustWait(w.send(proto.MethodSessionSubscribe, proto.SessionRef{Session: b.Session}), &other)
	_, closed := w.replies[closing]
	require.That(t, !closed && other.Meta.Phase == proto.PhaseLive, "another session waited for a slow Pi exit")

	// The frame that arrived during the exit is served afterwards, in order,
	// by a new Pi: closing a watched, saved session leaves it reopenable.
	w.mustWait(closing, nil)
	var op proto.OperationStatus
	w.mustWait(behind, &op)
	require.That(t, op.OperationID == q.OperationID && starts(t, f.root) == 3, "request behind the close was not served", op)
	w.waitPiTurn(op)
	models := callResult[proto.ModelsResult](w, proto.MethodSessionModels, proto.SessionRef{Session: a.Session})
	require.That(t, len(models.Models) > 0, models)
	require.That(t, w.snapshot(a.Session).Meta.Phase == proto.PhaseLive, "session did not restart for the waiting request")
}

// A request may need the index before it is admitted. While that read waits,
// for a free connection or for the disk, the session actor used to wait with
// it, and the next frame for that session then held the dispatcher.
func TestSlowIndexReadKeepsOtherSessionsResponsive(t *testing.T) {
	t.Parallel()
	e := piEdgeFixture(t)
	hold := daemon.InstallTailGate(e.s)
	a := e.warmPi(t, "warm", "warm")
	b := e.newEdgeSession(e.pi, "other")
	waiting, release := hold()
	defer release()
	closing := e.w.send(proto.MethodSessionClose, proto.SessionCloseParams{Session: a.Session})
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("the close never read the index")
	}
	behind := e.w.send(proto.MethodSessionSubscribe, proto.SessionRef{Session: a.Session})
	late := time.AfterFunc(2*time.Second, release)
	var other proto.Snapshot
	e.w.mustWait(e.w.send(proto.MethodSessionSubscribe, proto.SessionRef{Session: b.Session}), &other)
	require.That(t, late.Stop() && other.Meta.Phase == proto.PhaseLive, "another session waited for an index read")

	// The frame that arrived during the read stays behind the close: neither
	// is handled until the read returns. TestIndexReadOffTheActor has the order.
	_, closed := e.w.replies[closing]
	_, early := e.w.replies[behind]
	require.That(t, !closed && !early, "a request did not wait for the index read", closed, early)
	release()
	e.w.mustWait(closing, nil)
	e.w.mustWait(behind, nil)
}

// lockIndex holds the index's write lock until the test returns. It waits
// for a write of the daemon's own that is under way, as after a create.
func lockIndex(t *testing.T, state string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(state, "sessions", "index.sqlite")+"?_txlock=immediate&_pragma=busy_timeout(2000)")
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	tx, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	t.Cleanup(func() { tx.Rollback() })
}

// The index has one writer. While a write waits (here on a lock held by
// another connection, in production on fsync), reads for other sessions used
// to queue behind it on the same database connection.
func TestSlowIndexWriteKeepsOtherSessionsResponsive(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "state")
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = state })
	w := f.connect(t)
	a, b := w.create(), w.create()
	input := w.secondPiInput(a, "blocked submit")
	lockIndex(t, state)

	// Registration waits on the locked ledger. Other sessions remain readable.
	writing := w.send(proto.MethodSessionSubmit, input)
	var slowest time.Duration
	for done := false; !done; _, done = w.replies[writing] {
		start := time.Now()
		w.mustWait(w.send(proto.MethodSessionSubscribe, proto.SessionRef{Session: b.Session}), nil)
		slowest = max(slowest, time.Since(start))
	}
	err := w.wait(writing, nil)
	require.That(t, err != nil && err.Code == proto.CodeBackend, "submission did not fail on the locked index", err)
	require.Thatf(t, slowest < time.Second, "another session waited %v for an index write", slowest)
}

// The submission is registered on its session's actor. While
// it waits the actor takes nothing, so the next frame for that session used
// to hold the dispatcher, and with it every later frame of the connection.
func TestBlockedActorKeepsOtherSessionsResponsive(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "state")
	f := setupWith(t, "", func(c *daemon.Config) { c.StateDir = state })
	w := f.connect(t)
	a, b := w.create(), w.create()
	// Warm the directory first so the actor blocks on the write itself,
	// not on an asynchronous catalog lookup that later requests could pass.
	input := w.secondPiInput(a, "recover")
	lockIndex(t, state)

	behind := []uint64{
		w.send(proto.MethodSessionSubmit, input),
		w.send(proto.MethodSessionSubscribe, proto.SessionRef{Session: a.Session}),
		w.send(proto.MethodSessionSubscribe, proto.SessionRef{Session: a.Session}),
	}
	start := time.Now()
	w.mustWait(w.send(proto.MethodSessionSubscribe, proto.SessionRef{Session: b.Session}), nil)
	took := time.Since(start)
	for _, id := range behind {
		_, answered := w.replies[id]
		require.That(t, !answered, "a request did not wait for the index write, or another session waited with it", id)
	}
	require.Thatf(t, took < time.Second, "another session waited %v behind a blocked actor", took)

	// The requests behind the write are answered once it gives up the lock.
	err := w.wait(behind[0], nil)
	require.That(t, err != nil && err.Code == proto.CodeBackend, "submission did not fail on the locked index", err)
	w.mustWait(behind[1], nil)
	w.mustWait(behind[2], nil)
}
