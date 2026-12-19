//go:build linux

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// exitFixture is a live handle whose mailbox the test drives by hand, so the
// window between starting an exit and its completion is not a race.
type exitFixture struct {
	t *testing.T
	h *handle
	p *peer
}

func newExitFixture(t *testing.T) exitFixture {
	t.Helper()
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	t.Setenv("HOME", root)
	t.Setenv("MOGU_TEST_DIR", root)
	t.Setenv("MOGU_STATE_DIR", filepath.Join(root, "state"))
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	require.NoError(t, err)
	s, err := New(Config{Token: "test", Cwd: root, AgentDir: agent, Pi: bin})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	file := filepath.Join(agent, "sessions", "project", "watched.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
	h := newHandle(s, file, root)
	h.client, h.selected, err = pirpc.Start(bin, root, agent, file, "", nil, nil)
	require.NoError(t, err)
	c := h.client
	t.Cleanup(func() { c.Close() })
	h.phase, h.routes.epoch = proto.PhaseLive, 1
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	p := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 128)}
	h.subscribeTestPeer(p, proto.SessionRef{})
	return exitFixture{t, h, p}
}

// exited runs the completion that the exit worker posts to the actor.
func (f exitFixture) exited() {
	f.t.Helper()
	select {
	case done := <-f.h.jobs:
		done()
	case <-f.p.ctx.Done():
		f.t.Fatal("Pi exit was never reported to the actor")
	}
}

// request delivers a request and gives the actor its turn, as its loop does.
func (f exitFixture) request(id uint64, size int, lost error, run func()) {
	f.t.Helper()
	require.That(f.t, f.h.deliver(f.p, id, size, lost, run), "request not taken", id)
	f.h.takeDelivered()
}

// replies returns the queued replies, by request ID, without waiting.
func (f exitFixture) replies() map[uint64]*proto.Error {
	f.t.Helper()
	out := map[uint64]*proto.Error{}
	for {
		select {
		case msg := <-f.p.out:
			var frame proto.Frame
			require.NoError(f.t, json.Unmarshal(msg.data, &frame))
			if frame.Event == "" {
				out[frame.ID] = frame.Error
			}
		default:
			return out
		}
	}
}

// stop must hand the process wait to a worker: the actor stays fenced and
// published as stopping, and still owns the client, until the worker reports.
func TestStopReleasesPiOffTheActor(t *testing.T) {
	f := newExitFixture(t)
	h, c := f.h, f.h.client
	var results []error
	h.stop(func(err error) { results = append(results, err) })
	require.That(t, len(results) == 0 && h.phase == proto.PhaseStopping && h.client == c && h.routes.piClosing == c && h.batches == nil,
		"stop did not leave the exit pending", h.phase, len(results))
	started := false
	h.ensureLive(func(err error) { started = err == nil })
	require.That(t, !started && h.client == c, "a new Pi started beside the exiting one")
	// A second stop shares the one exit instead of waiting for it in place.
	h.stop(func(err error) { results = append(results, err) })
	require.That(t, len(results) == 0, "second stop did not wait for the pending exit")
	f.exited()
	require.That(t, slices.Equal(results, []error{nil, nil}) && h.phase == proto.PhaseCold && h.client == nil && h.routes.piClosing == nil && h.routes.piExit == nil,
		"exit not settled", h.phase, results)
}

// A failure reported while Pi exits decides the outcome. A stop that is
// waiting must not report a clean release: its caller may delete the file.
func TestFailureDuringPiExit(t *testing.T) {
	for _, force := range []bool{false, true} {
		f := newExitFixture(t)
		h := f.h
		var result error
		called := 0
		then := func(err error) { result, called = err, called+1 }
		if force {
			h.forceClosePi(then)
		} else {
			h.stop(then)
		}
		h.failed(errors.New("identity drifted"))
		require.That(t, called == 0 && h.phase == proto.PhaseStopping, "failure did not wait for the exit", force, h.phase)
		f.exited()
		require.That(t, called == 1 && result != nil && h.phase == proto.PhaseFailed && strings.Contains(h.failure, "identity drifted") && h.client == nil,
			"failure lost during the exit", force, called, result, h.phase, h.failure)
		if force {
			require.That(t, wireErr(result).Reason == "stale_binding", result)
		} else {
			require.That(t, strings.Contains(result.Error(), "identity drifted"), result)
		}
	}
}

// Requests behind a graceful exit keep their order and are each answered:
// replayed, refused past the bound, or told the session is gone.
func TestRequestsBehindPiExit(t *testing.T) {
	gone := problem(proto.CodeNotFound, "session closed")
	t.Run("ordered and bounded", func(t *testing.T) {
		f := newExitFixture(t)
		h := f.h
		var order []int
		h.stop(func(error) { order = append(order, -1) })
		for i := range maxParkedCalls {
			f.request(uint64(i+1), 1, gone, func() { order = append(order, i) })
		}
		f.request(99, 1, gone, func() { t.Error("request ran past the bound") })
		got := f.replies()
		require.That(t, len(order) == 0 && len(got) == 1 && got[99] != nil && got[99].Reason == "binding_closing", "bound not enforced", order, got)
		f.exited()
		want := []int{-1}
		for i := range maxParkedCalls {
			want = append(want, i)
		}
		require.That(t, slices.Equal(order, want), "requests did not follow the exit in arrival order", order)
		f.request(100, 1, gone, func() { order = nil })
		require.That(t, order == nil, "a request waited without a pending exit")
	})
	t.Run("oversized", func(t *testing.T) {
		f := newExitFixture(t)
		h := f.h
		h.stop(func(error) {})
		ran := 0
		f.request(1, rpcReadLimit, gone, func() { ran++ })
		f.request(2, 1, gone, func() { ran++ })
		got := f.replies()
		require.That(t, ran == 0 && len(got) == 1 && got[2] != nil && got[2].Reason == "binding_closing", "retained more than one frame limit", got)
		f.exited()
		require.That(t, ran == 1, "kept request not replayed", ran)
	})
	t.Run("session gone", func(t *testing.T) {
		f := newExitFixture(t)
		h := f.h
		delete(h.subs, f.p)
		h.stop(func(error) { h.released("closed") }) // unwatched: the handle retires
		f.request(1, 1, gone, func() { t.Error("request ran on a retired handle") })
		f.exited()
		got := f.replies()
		require.That(t, h.retired && got[1] != nil && got[1].Code == proto.CodeNotFound, "request behind a retired session got no reply", h.retired, got)
	})
	t.Run("forced close refuses", func(t *testing.T) {
		f := newExitFixture(t)
		h := f.h
		h.forceClosePi(func(error) {})
		ran := false
		f.request(1, 1, gone, func() { ran = true })
		require.That(t, ran, "a forced close kept a request instead of letting it be refused")
		f.exited()
	})
	t.Run("actor gone", func(t *testing.T) {
		f := newExitFixture(t)
		h := f.h
		h.stop(func(error) {})
		f.request(1, 1, gone, func() { t.Error("request ran after the actor ended") })
		h.dropParked()
		got := f.replies()
		require.That(t, got[1] != nil && got[1].Code == proto.CodeNotFound, "request lost with its actor", got)
		require.That(t, !h.deliver(f.p, 2, 1, gone, func() { t.Error("request ran after the actor ended") }), "request kept for an actor that ended")
		f.exited()
	})
}

// The caller of deliver serves a whole connection. It must go on to the next
// frame whatever the actor is doing, here a job that does not return.
func TestDeliverDoesNotWaitForTheActor(t *testing.T) {
	f := newExitFixture(t)
	h := f.h
	gone := problem(proto.CodeNotFound, "session closed")
	h.s.wg.Add(1)
	go h.loop()
	blocked, release := make(chan struct{}), make(chan struct{})
	require.That(t, h.post(func() { close(blocked); <-release }))
	<-blocked
	var order []int // the actor's
	taken, handled := make(chan bool, 1), make(chan []int, 1)
	go func() {
		ok := true
		for i := range maxParkedCalls {
			ok = h.deliver(f.p, uint64(i+1), 1, gone, func() {
				if order = append(order, i); i == maxParkedCalls-1 {
					handled <- slices.Clone(order)
				}
			}) && ok
		}
		taken <- h.deliver(f.p, 99, 1, gone, func() { order = append(order, 99) }) && ok
	}()
	select {
	case ok := <-taken:
		require.That(t, ok, "a live actor refused delivery")
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("delivery waited for the actor")
	}
	got := f.replies()
	require.That(t, len(got) == 1 && got[99] != nil && got[99].Code == proto.CodeBusy, "bound not enforced while the actor was blocked", got)

	// The actor handles them, in order, when it is free again.
	close(release)
	want := make([]int, maxParkedCalls)
	for i := range want {
		want[i] = i
	}
	select {
	case ran := <-handled:
		require.That(t, slices.Equal(ran, want), "delivered requests lost their order", ran)
	case <-time.After(5 * time.Second):
		t.Fatal("delivered requests were not handled")
	}

	require.That(t, h.post(func() { h.retired = true }))
	<-h.done
	require.That(t, !h.deliver(f.p, 100, 1, gone, func() {}), "request kept for an actor that ended")
}
