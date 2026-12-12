//go:build linux

package daemon_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	piruntime "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
)

func TestMultiBackendNoReplayFanout(t *testing.T) {
	root := t.TempDir()
	fk := drivertest.New(drivertest.Config{Models: []driver.Model{{Provider: "p", ID: "m"}}})
	reg, err := driver.NewRegistry(driver.Instance{ID: "f", Kind: "fake", Driver: fk, Health: driver.Ready})
	if err != nil {
		t.Fatal(err)
	}
	cfg := daemon.Config{Token: "secret", Cwd: root, StateDir: root + "/state", Backends: reg, NoPlanUsage: true}
	f, stop := recoveryDaemon(t, cfg)
	a := recoveryPeer(t, f)
	var p proto.ModelsPreviewResult
	a.call("models.preview", nil, &p)
	if len(p.Routes) != 1 {
		t.Fatal(p)
	}
	var created proto.SessionOpened
	r := p.Routes[0].RouteID
	a.call("session.new", proto.SessionNewParams{CreationID: "once", RouteID: r}, &created)
	h := created.Session
	entered, release := make(chan struct{}, 1), make(chan struct{})
	fk.Plan("lost", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: release, Err: io.ErrUnexpectedEOF}})
	v := proto.SubmitParams{Session: h.Session, OperationID: "lost", ExpectedSelectionVersion: &h.SelectionVersion, RouteID: r, Intent: "next", Text: "once"}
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
			if err == nil || err.Code != proto.CodeUnavailable || err.Reason != "queue_limit" {
				t.Fatal("did not enforce queue limit", err)
			}
		} else if err != nil || op.State != "queued" {
			t.Fatal(op, err)
		}
	}
	for i := range 8 {
		peers[i].call("session.cancelPending", proto.OperationRef{Session: h.Session, OperationID: fmt.Sprintf("next-%d", i)}, &op)
		if op.State != "cancelled" {
			t.Fatal(op)
		}
	}
	close(release)
	if e := a.wait(first, &op); e != nil || op.State != "unknown" {
		t.Fatal(op, e)
	}
	for n, w := range peers {
		if e := w.wait(ids[n], &op); e != nil || op.OperationID != "lost" {
			t.Fatal(op, e)
		}
		w.c.CloseNow()
	}
	stop()
	f, _ = recoveryDaemon(t, cfg)
	w := recoveryPeer(t, f)
	w.call("session.open", proto.SessionOpenParams{LogicalID: h.LogicalID}, &created)
	v.Session = created.Session.Session
	w.call("session.submit", v, &op)
	if op.State != "unknown" {
		t.Fatal(op)
	}
	if c := fk.Counts(); c.AcceptedTurns != 1 || c.NativeSends != 1 || c.Opened != 1 || c.Writers != 0 {
		t.Fatal(c)
	}
}

func TestMultiBackendTwentySubscribers(t *testing.T) {
	fd := func() int {
		files, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		return len(files)
	}
	baseFD, baseG := fd(), runtime.NumGoroutine()
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	t.Setenv("HOME", root)
	t.Setenv("MOGU_TEST_DIR", root)
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	if err != nil {
		t.Fatal(err)
	}
	cfg := daemon.Config{Cwd: root, Token: "secret", StateDir: root + "/state", NoPlanUsage: true, AgentDir: agent, Pi: bin}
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
		for _, e := range w.events {
			if e.Event == proto.EventSessionPatch {
				t.Fatal("patch before subscribe response")
			}
		}
		w.events = nil
	}
	activeFD, activeG := fd(), runtime.NumGoroutine()
	if starts(t, root) != 1 {
		t.Fatal("subscribe started extra Pi")
	}
	if l, err := piruntime.AcquireSession(agent, info.File); err == nil {
		l.Close()
		t.Fatal("writer lock was not held")
	} else {
		var busy *piruntime.SessionBusyError
		if !errors.As(err, &busy) {
			t.Fatal(err)
		}
	}
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: info.Session, Text: "fixture"}, nil)
	waitFor(t, 3*time.Second, "completed fixture stream", func() bool {
		s := a.snapshot(info.Session)
		return s.Meta.Status == proto.StatusIdle && strings.Contains(stringify(s.Items), "Fixture prompt completed")
	})
	for i, w := range peers {
		want := w.snapshot(info.Session)
		delta := false
		for _, ev := range w.events {
			if ev.Event != proto.EventSessionPatch {
				continue
			}
			var p proto.Patch
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				t.Fatal(err)
			}
			if err := snaps[i].Apply(p); err != nil {
				t.Fatalf("reader %d: %v", i, err)
			}
			delta = delta || len(p.Deltas) > 0
		}
		if !delta || stringify(want) != stringify(snaps[i]) {
			t.Fatal("snapshot/delta disagreement", i, delta)
		}
	}
	for _, w := range peers {
		w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: info.Session}, nil)
		w.c.CloseNow()
	}
	waitFor(t, 3*time.Second, "idle writer process exited", func() bool { return !alive(pid) })
	lease, err := piruntime.AcquireSession(agent, info.File)
	if err != nil {
		t.Fatal(err)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, "idle daemon releases peer and writer resources", func() bool { return fd() <= idleFD+2 && runtime.NumGoroutine() <= idleG+2 })
	t.Logf("running daemon before → with 20 readers → idle: fd %d→%d→%d; goroutines %d→%d→%d", idleFD, activeFD, fd(), idleG, activeG, runtime.NumGoroutine())
	control.c.CloseNow()
	stop()
	waitFor(t, 2*time.Second, "transport goroutines and descriptors reclaimed", func() bool { return fd() <= baseFD+2 && runtime.NumGoroutine() <= baseG+2 })
	t.Logf("20 subscribers; starts=%d; after idle pid gone, exclusive lease reacquired; after stop fd %d→%d goroutines %d→%d", starts(t, root), baseFD, fd(), baseG, runtime.NumGoroutine())
}
