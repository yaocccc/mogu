//go:build linux

package daemon_test

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendNoReplayFanout(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	fk := drivertest.New(drivertest.Config{Models: []driver.Model{{Provider: "p", ID: "m"}}})
	reg, err := driver.NewRegistry(driver.Instance{ID: "f", Kind: "fake", Driver: fk, Health: driver.Ready})
	require.NoError(t, err)
	cfg := daemon.Config{Token: "secret", Cwd: root, StateDir: root + "/state", Backends: reg, NoPlanUsage: true}
	f, stop := recoveryDaemon(t, cfg)
	a := recoveryPeer(t, f)
	p := callResult[proto.ModelsPreviewResult](a, "models.preview", nil)
	require.That(t, len(p.Routes) == 1, p)
	var created proto.SessionOpened
	r := p.Routes[0].RouteID
	a.call("session.new", proto.SessionNewParams{RouteID: r}, &created)
	h := created.Session
	entered, release := make(chan struct{}, 1), make(chan struct{})
	fk.Plan("lost", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: release, Err: io.ErrUnexpectedEOF}})
	v := proto.SubmitParams{Session: h.Session, OperationID: "lost", RouteID: r, Intent: "next", Text: "once"}
	first := a.send("session.submit", v)
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("no native acceptance")
	}
	var ids []uint64
	var peers []*wire
	for range 20 {
		w := recoveryPeer(t, f)
		w.snapshot(h.Session)
		peers = append(peers, w)
		ids = append(ids, w.send("session.submit", v))
	}
	// A stalled native ACK must not turn waiting clients into an unbounded
	// queue. The duplicate submit IDs above use no new slots.
	queued := v
	var op proto.OperationStatus
	for i := range 9 {
		queued.OperationID = fmt.Sprintf("next-%d", i)
		w := peers[i]
		err := w.wait(w.send("session.submit", queued), &op)
		if i == 8 {
			require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "queue_limit", "did not enforce queue limit", err)
		} else if err != nil || op.State != "queued" {
			t.Fatal(op, err)
		}
	}
	for i := range 8 {
		peers[i].call("session.cancelPending", proto.OperationRef{Session: h.Session, OperationID: fmt.Sprintf("next-%d", i)}, &op)
		require.That(t, op.State == "cancelled", op)
	}
	close(release)
	firstErr := a.wait(first, &op)
	require.That(t, firstErr == nil && op.State == "unknown", op, firstErr)
	for n, w := range peers {
		replyErr := w.wait(ids[n], &op)
		require.That(t, replyErr == nil && op.OperationID == "lost", op, replyErr)
		w.c.CloseNow()
	}
	stop()
	f, _ = recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	w.call("session.open", proto.SessionOpenParams{LogicalID: h.LogicalID}, &created)
	v.Session = created.Session.Session
	w.call("session.submit", v, &op)
	require.That(t, op.State == "unknown", op)
	counts := fk.Counts()
	require.That(t, counts.AcceptedTurns == 1 && counts.NativeSends == 1 && counts.Opened == 1 && counts.Writers == 0, counts)
}

func TestMultiBackendTwentySubscribers(t *testing.T) {
	t.Setenv("MOGU_TEST_PI_ACK", "gated")
	fd := func() int {
		files, err := os.ReadDir("/proc/self/fd")
		require.NoError(t, err)
		return len(files)
	}
	baseFD, baseG := fd(), runtime.NumGoroutine()
	cfg := recoveryPiConfig(t)
	cfg.IdleTimeout = 150 * time.Millisecond
	root := cfg.Cwd
	f, stop := recoveryDaemon(t, cfg)
	// Keep one authenticated control socket (not a subscriber) throughout.
	control := recoveryPeer(t, f)
	control.call("sessions.list", proto.SessionsListParams{Limit: 1}, nil)
	idleFD, idleG := fd(), runtime.NumGoroutine()
	a := f.connect(t)
	info := a.create()
	pid := pidOf(t, info)
	peers := []*wire{a}
	for len(peers) < 20 {
		peers = append(peers, f.connect(t))
	}
	snaps := make([]proto.Snapshot, len(peers))
	for i, w := range peers {
		snaps[i] = w.snapshot(info.Session)
		require.That(t, !hasEvent(w.events, proto.EventSessionPatch), "patch before subscribe response")
		w.events = nil
	}
	activeFD, activeG := fd(), runtime.NumGoroutine()
	require.That(t, starts(t, root) == 1, "subscribe started extra Pi")
	a.turn(info, "fixture")
	f.control(t, info, `{"type":"fixture_release_stream"}`)
	deadline := time.Now().Add(10 * time.Second)
	for {
		s := a.snapshot(info.Session)
		if s.Meta.Status == proto.StatusIdle && strings.Contains(stringify(s.Items), "Fixture prompt completed") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out: completed fixture stream")
		}
		time.Sleep(50 * time.Millisecond)
	}
	for i, w := range peers {
		want := w.snapshot(info.Session)
		delta := false
		for _, p := range decodedWireEvents[proto.Patch](t, w.events, proto.EventSessionPatch) {
			applyErr := snaps[i].Apply(p)
			require.Thatf(t, applyErr == nil, "reader %d: %v", i, applyErr)
			delta = delta || len(p.Deltas) > 0
		}
		require.That(t, delta && stringify(want) == stringify(snaps[i]), "snapshot/delta disagreement", i, delta)
	}
	for _, w := range peers {
		w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: info.Session}, nil)
		w.c.CloseNow()
	}
	waitFor(t, 3*time.Second, "idle writer process exited", func() bool { return !alive(pid) })
	waitFor(t, 2*time.Second, "idle daemon releases peer and writer resources", func() bool { return fd() <= idleFD+2 && runtime.NumGoroutine() <= idleG+2 })
	t.Logf("running daemon before → with 20 readers → idle: fd %d→%d→%d; goroutines %d→%d→%d", idleFD, activeFD, fd(), idleG, activeG, runtime.NumGoroutine())
	control.c.CloseNow()
	stop()
	waitFor(t, 2*time.Second, "transport goroutines and descriptors reclaimed", func() bool { return fd() <= baseFD+2 && runtime.NumGoroutine() <= baseG+2 })
	t.Logf("20 subscribers; starts=%d; after idle pid gone; after stop fd %d→%d goroutines %d→%d", starts(t, root), baseFD, fd(), baseG, runtime.NumGoroutine())
}
