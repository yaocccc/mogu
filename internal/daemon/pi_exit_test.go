//go:build linux

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// exitFixture is a live handle whose mailbox the test drives by hand, so the
// window between starting an exit and its completion is not a race.
type exitFixture struct {
	t       *testing.T
	h       *handle
	p       *peer
	running bool
}

func newExitFixture(t *testing.T) *exitFixture {
	t.Helper()
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	t.Setenv("HOME", root)
	t.Setenv("MOGU_TEST_DIR", root)
	t.Setenv("MOGU_STATE_DIR", filepath.Join(root, "state"))
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	require.NoError(t, err)
	s, err := New(Config{Token: "test", Cwd: root, BackendConfigs: FixturePiBackend(agent, bin)})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	p := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 128)}
	rel := filepath.Join("project", "watched.jsonl")
	file := filepath.Join(agent, "sessions", rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
	h := newHandle(s, file, root)
	f := &exitFixture{t: t, h: h, p: p}
	t.Cleanup(func() {
		if !f.running { // otherwise loop owns shutdown
			select {
			case <-h.done:
			default:
				close(h.done)
			}
			h.endRoutes()
			h.ops.Wait()
		}
	})
	i, _, ok := s.primaryFileInstance()
	require.That(t, ok, "missing primary Pi")
	w, err := h.routes.controller.Open(ctx, s.backends, i.ID, driver.OpenRequest{Epoch: 1, CWD: root, CreatePath: rel})
	h.routes.writer, h.routes.writerInstance = w, i.ID
	require.NoError(t, err)
	row, m, err := s.fileMember(ctx, file, true)
	require.NoError(t, err)
	require.That(t, m.Instance == i.ID && m.Key == w.Source().Key, "unexpected writer", m, w.Source())
	h.logicalID, h.nativeRef, h.source, h.availability = row.ID, m, m.Instance, m.Availability
	h.state.ID, h.phase, h.routes.epoch = m.Key.ID, proto.PhaseLive, w.Source().Epoch
	h.refreshSelectedFile()
	h.primePresentation()
	h.watchRoute(w)
	f.event(f.callback()) // initial IdentityReady, before hand-counting other jobs
	h.publish()
	h.subscribeTestPeer(p, proto.SessionRef{})
	return f
}

func (f *exitFixture) start() {
	f.t.Helper()
	require.NoError(f.t, f.h.s.startHandle(f.h))
	f.running = true
}

// event counts actor turns just like loop, including off-actor read returns.
func (f *exitFixture) event(run func()) {
	run()
	f.h.turn++
}

func (f *exitFixture) callback() func() {
	f.t.Helper()
	select {
	case job := <-f.h.jobs:
		return job
	case <-f.p.ctx.Done():
		f.t.Fatal("no controller callback", f.p.ctx.Err())
		return nil
	}
}

// The event stream's EOF may reach the mailbox before the release result.
func (f *exitFixture) exited() {
	f.t.Helper()
	r := &f.h.routes
	require.That(f.t, r.releasing(r.writer) && r.ownsClose(r.close), "no pending release")
	for r.close.phase == closeReleasing {
		f.event(f.callback())
	}
}

// request delivers a request and gives the actor its turn, as its loop does.
func (f *exitFixture) request(id uint64, size int, lost error, run func()) {
	f.t.Helper()
	require.That(f.t, f.h.deliver(f.p, proto.Frame{ID: id, Params: make([]byte, size)}, lost, run), "request not taken", id)
	f.arrived()
}

// Requests that must wait do not invalidate an outstanding index read.
func (f *exitFixture) arrived() {
	if f.h.takeDelivered() {
		f.h.turn++
	}
}

// replies returns the queued replies, by request ID, without waiting.
func (f *exitFixture) replies() map[uint64]*proto.Error {
	f.t.Helper()
	out := map[uint64]*proto.Error{}
	for {
		select {
		case msg := <-f.p.out:
			var frame proto.Frame
			require.NoError(f.t, json.Unmarshal(msg.data, &frame))
			if frame.Event == "" {
				_, duplicate := out[frame.ID]
				require.That(f.t, !duplicate, "duplicate reply", frame.ID)
				out[frame.ID] = frame.Error
			}
		default:
			return out
		}
	}
}

// Release must hand the process wait to a worker. Until its callback the
// actor still owns the writer, fences native actions and parks later calls.
func TestStopReleasesPiOffTheActor(t *testing.T) {
	f := newExitFixture(t)
	h, w := f.h, f.h.routes.writer
	var results []error
	h.releaseRouteWriter(releaseGraceful, func(err error) { results = append(results, err) })
	require.That(t, len(results) == 0 && h.phase == proto.PhaseStopping && h.snapshot.Meta.Phase == proto.PhaseStopping &&
		h.routes.writer == w && h.routes.closing() && h.routes.releasing(w) && h.gracefulExit.Load(),
		"stop did not leave the exit pending", h.phase, len(results))
	_, err := h.nativeOwner(f.p, false)
	require.That(t, err != nil && wireErr(err).Reason == "binding_closing" && h.routes.writer == w, "writer not fenced", err)
	// A second delivered close waits in FIFO order, then sees a cold session.
	call := testSessionCall(t, proto.Frame{ID: 2, Method: proto.MethodSessionClose, Params: marshal(proto.SessionCloseParams{Session: h.id})})
	f.request(2, len(call.Params), problem(proto.CodeNotFound, "session closed"), func() {
		require.That(t, len(results) == 1 && h.routes.writer == nil, "second close overtook the first")
		h.routeRequest(f.p, call)
	})
	require.That(t, len(results) == 0 && len(f.replies()) == 0, "second close did not wait for the pending exit")
	f.exited()
	got := f.replies()
	second, replied := got[2]
	require.That(t, slices.Equal(results, []error{nil}) && replied && second == nil && len(got) == 1 &&
		h.phase == proto.PhaseCold && h.routes.writer == nil && !h.routes.closing() && !h.gracefulExit.Load(),
		"exit not settled", h.phase, results, got)
}

// A nonzero writer exit must not become a successful close, even when the
// controller can reap it. A caller may delete the file on a clean release.
func TestFailureDuringPiExit(t *testing.T) {
	for _, force := range []bool{false, true} {
		f := newExitFixture(t)
		h := f.h
		// Take BindingError, but leave the EOF job pending so the close
		// owns the one release and its callback observes the failed exit.
		h.routes.live.state.Working = &view.Working{Active: true, Present: true}
		control := filepath.Join(h.state.Cwd, "control-"+h.state.ID+".jsonl")
		require.NoError(t, os.WriteFile(control, []byte(`{"type":"fixture_exit"}`+"\n"), 0600))
		for h.routes.live.state.Working.Active {
			f.event(f.callback())
		}
		require.That(t, !h.routes.closing() && h.phase == proto.PhaseLive && !h.snapshot.Meta.Working.Active, "missed the transport failure", h.phase)
		var results []error
		mode := releaseGraceful
		if force {
			mode = releaseForce
		}
		h.releaseRouteWriter(mode, func(err error) { results = append(results, err) })
		require.That(t, len(results) == 0 && h.routes.releasing(h.routes.writer) && (force || h.phase == proto.PhaseStopping),
			"failure did not wait for the exit", force, h.phase)
		f.exited()
		require.That(t, len(results) == 1 && results[0] != nil && h.phase == proto.PhaseFailed && h.failure == "writer exited" &&
			h.routes.writer == nil && !h.routes.closing() && h.routes.cleanupFenced && !h.gracefulExit.Load(),
			"failure lost during the exit", force, results, h.phase, h.failure)
		if force {
			require.That(t, wireErr(results[0]).Reason == "cleanup_pending", results)
		} else {
			require.That(t, errors.Is(results[0], driver.ErrUnconfirmedExit), results)
		}
	}
}

func TestKnownWriterCleanupIsolation(t *testing.T) {
	h := newExitFixture(t).h
	key := h.nativeRef.Key
	s := Server{routeCleanup: map[*execution.Session]string{h.routes.writer: h.source}}
	require.That(t, key.ID != "" && s.blockedRouteWriter("other", key), "same native writer admitted via another instance")
	require.That(t, s.blockedRouteWriter(h.source, driver.NativeKey{}), "creation admitted during cleanup")
	key.Namespace += "-other"
	require.That(t, !s.blockedRouteWriter("other", key), "unrelated namespace blocked")
}

// A positive native answer cannot override new actor work or authorize a
// different attempt on the same binding.
func TestPiCloseRechecksIdle(t *testing.T) {
	for _, change := range []string{"busy", "preparing", "retry"} {
		t.Run(change, func(t *testing.T) {
			f := newExitFixture(t)
			h, r := f.h, &f.h.routes
			w := r.writer
			h.confirmRouteClose(f.p, proto.Frame{ID: 1})
			late := f.callback()
			ready := parkDelegateWake(t, h, proto.SubmitParams{OperationID: "wake", RouteID: "route", Text: "report"})
			switch change {
			case "busy":
				h.inflight++
			case "preparing":
				r.sending = &routeInput{dispatch: dispatchPreparing}
			case "retry":
				require.That(t, r.finishClose(r.close), "missing first probe")
				_, ok := r.beginCloseProbe()
				require.That(t, ok, "retry not admitted")
			}
			pending := r.close
			f.event(late)
			got := f.replies()
			require.That(t, got[1] != nil && got[1].Code == proto.CodeBusy && r.writer == w && !r.releasing(w),
				"stale idle proof started release", got)
			if change == "retry" {
				require.That(t, r.ownsProbe(pending) && r.wakeReady == ready, "old idle answer cleared the retry")
			} else {
				require.That(t, !r.closing(), "busy probe retained the admission fence")
				if change == "preparing" {
					require.That(t, r.wakeReady == ready, "wake bypassed pending send")
					r.sending = nil
					h.publish()
				}
				select {
				case <-ready:
				default:
					t.Fatal("report not released after busy probe")
				}
			}
		})
	}
}

func TestPiCloseWithPendingWake(t *testing.T) {
	f := newExitFixture(t)
	h := f.h
	delete(h.subs, f.p)
	h.confirmRouteClose(f.p, proto.Frame{ID: 1})
	probe := f.callback()
	ready := parkDelegateWake(t, h, proto.SubmitParams{OperationID: "wake", RouteID: "route", Text: "report"})
	f.event(probe)
	require.That(t, h.routes.wakeReady == ready, "wake released before writer exit")
	h.last = time.Now().Add(-h.s.cfg.ColdGrace)
	f.exited()
	h.expire()
	select {
	case <-ready:
		require.That(t, !h.retired && h.coldCandidate(), "lost pending wake on unwatched close", h.retired, h.phase)
	default:
		t.Fatal("wake not released after close")
	}
}

// An identity failure owns release even if an earlier idle query succeeded.
func TestPiIdentityFailureDuringClose(t *testing.T) {
	f := newExitFixture(t)
	h, w := f.h, f.h.routes.writer
	h.confirmRouteClose(f.p, proto.Frame{ID: 1})
	probe := f.callback()
	called := 0
	h.failRouteIdentity(w, func() {
		called++
		require.That(t, h.phase == proto.PhaseFailed && h.routes.writer == nil, "early identity callback")
	})
	require.That(t, called == 0 && h.phase == proto.PhaseStopping && h.routes.releasing(w) && h.routes.cleanupFenced,
		"identity failure did not wait for release")
	f.event(probe)
	got := f.replies()
	require.That(t, got[1] != nil && got[1].Code == proto.CodeBusy && h.routes.releasing(w) && called == 0,
		"idle proof survived identity loss", got)
	// An abort checks active close, not the independent cleanup fence.
	h.routeRequest(f.p, testSessionCall(t, proto.Frame{ID: 2, Method: proto.MethodSessionAbort, Params: marshal(proto.SessionRef{Session: h.id})}))
	got = f.replies()
	require.That(t, !h.routes.stopping && got[2] != nil && got[2].Reason == "binding_closing",
		"late idle result admitted an abort during identity release", got, h.routes.stopping)
	f.exited()
	require.That(t, called == 1 && h.failure == "unexpected native session identity" && h.phase == proto.PhaseFailed && h.routes.writer == nil && !h.retired,
		"identity failure lost", called, h.phase, h.failure)
}

// Requests behind a graceful exit keep their order and are each answered:
// replayed, refused past the bound, or told the session is gone.
func TestRequestsBehindPiExit(t *testing.T) {
	gone := problem(proto.CodeNotFound, "session closed")
	t.Run("ordered and bounded", func(t *testing.T) {
		f := newExitFixture(t)
		h := f.h
		var order []int
		h.releaseRouteWriter(releaseGraceful, func(err error) {
			require.NoError(t, err)
			order = append(order, -1)
		})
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
		h.releaseRouteWriter(releaseGraceful, nil)
		ran := 0
		f.request(1, rpcReadLimit, gone, func() { ran++ })
		f.request(2, 1, gone, func() { ran++ })
		got := f.replies()
		require.That(t, ran == 0 && len(got) == 1 && got[2] != nil && got[2].Reason == "binding_closing", "retained more than one frame limit", got)
		f.exited()
		require.That(t, ran == 1, "kept request not replayed", ran)
	})
	reportDuringRelease := func(t *testing.T, retiring bool) {
		f := newExitFixture(t)
		h, ctx, file := f.h, f.p.ctx, f.h.file
		delete(h.subs, f.p)
		require.NoError(t, os.WriteFile(filepath.Join(h.s.FileRoot(), "models.json"), []byte(`{"providers":{"test":{"models":[{"id":"fixture-model"}]}}}`), 0600))
		route, err := h.s.delegateRoute(ctx, h.state.Cwd, DelegateProfile{Backend: h.source, Model: "fixture-model"})
		require.NoError(t, err)
		require.NoError(t, h.s.index.FenceSettings(ctx, h.logicalID, h.nativeRef.Key))
		require.NoError(t, h.s.index.ConfirmSettings(ctx, h.logicalID, h.nativeRef.Key, route.RouteID, ""))
		h.releaseRouteWriter(releaseGraceful, nil)
		// Burst past the eight-probe limit. Hold each turn until its own ACK.
		count := 9
		if retiring {
			count = 1
		}
		keys := make([]string, count)
		for i := range keys {
			keys[i] = fmt.Sprintf("%032x", i)
		}
		type result struct {
			key string
			localReply
		}
		done := make(chan result, len(keys))
		gate := func(key string) string { return filepath.Join(os.Getenv("MOGU_TEST_DIR"), "hold-slow-"+key) }
		h.s.mu.Lock()
		h.s.byLogical[h.logicalID] = h
		h.s.mu.Unlock()
		deliver := func() {
			for _, key := range keys {
				require.NoError(t, os.WriteFile(gate(key), nil, 0600))
				p := h.s.localPeer(ctx, h.logicalID)
				go func() {
					v, err := p.sendAgentMessage(h.logicalID, "/mogu-gated-slow "+key, 0, time.Now().UnixNano())
					done <- result{key, localReply{v, err}}
				}()
				select {
				case <-h.arrived:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
		}
		if retiring {
			// Deliver after the queue check but before retirement removes
			// the old handle from the logical registry.
			key := deferredFlightKey{rev: h.snapshot.Revision + 1}
			h.deferredFlights = map[deferredFlightKey]*deferredFlight{key: {key: key, cancel: deliver}}
			f.exited()
			require.That(t, h.retired, "expected the unwatched handle to retire")
		} else {
			deliver()
			f.arrived()
			require.That(t, h.gracefulExit.Load() && len(h.parked) == len(keys) && h.routes.wakeReady == nil, "report did not wait behind release")
			f.exited()
			require.That(t, !h.retired, "unwatched close lost the parked report")
			f.start()
		}
		seen := make(map[string]bool)
		for range keys {
			got := <-done
			require.NoError(t, got.err)
			op := got.value.(acceptedReport)
			require.That(t, op.State == "accepted" && op.LogicalID == h.logicalID && op.OperationID != "" && !seen[op.OperationID], op)
			seen[op.OperationID] = true
			require.NoError(t, os.Remove(gate(got.key)))
		}
		body, err := os.ReadFile(file)
		require.NoError(t, err)
		for _, key := range keys {
			require.That(t, bytes.Count(body, []byte("/mogu-gated-slow "+key)) == 1, "expected one report in the resumed session", key)
		}
	}
	t.Run("delegate report during release", func(t *testing.T) { reportDuringRelease(t, false) })
	t.Run("delegate report during retirement", func(t *testing.T) { reportDuringRelease(t, true) })
	t.Run("session gone", func(t *testing.T) {
		f := newExitFixture(t)
		h := f.h
		delete(h.subs, f.p)
		h.releaseRouteWriter(releaseGraceful, nil) // unwatched: the handle retires
		f.request(1, 1, gone, func() { t.Error("request ran on a retired handle") })
		f.exited()
		got := f.replies()
		require.That(t, h.retired && got[1] != nil && got[1].Code == proto.CodeNotFound, "request behind a retired session got no reply", h.retired, got)
	})
	t.Run("forced close refuses", func(t *testing.T) {
		f := newExitFixture(t)
		h := f.h
		h.releaseRouteWriter(releaseForce, func(err error) { f.p.reply(2, nil, err) })
		f.request(1, 1, gone, func() {
			h.routeRequest(f.p, testSessionCall(t, proto.Frame{ID: 1, Method: proto.MethodSessionClose, Params: marshal(proto.SessionCloseParams{Session: h.id})}))
		})
		got := f.replies()
		require.That(t, len(got) == 1 && got[1] != nil && got[1].Reason == "binding_closing", "forced close did not refuse immediately", got)
		f.exited()
		got = f.replies()
		err, ok := got[2]
		require.That(t, ok && err == nil && len(got) == 1 && h.phase == proto.PhaseCold, "forced release did not finish", got)
	})
	t.Run("actor gone", func(t *testing.T) {
		f := newExitFixture(t)
		h := f.h
		h.releaseRouteWriter(releaseGraceful, nil)
		f.request(1, 1, gone, func() { t.Error("request ran after the actor ended") })
		h.dropParked()
		got := f.replies()
		require.That(t, got[1] != nil && got[1].Code == proto.CodeNotFound, "request lost with its actor", got)
		require.That(t, !h.deliver(f.p, proto.Frame{ID: 2}, gone, func() { t.Error("request ran after the actor ended") }), "request kept for an actor that ended")
		f.exited()
	})
}

// The caller of deliver serves a whole connection. It must go on to the next
// frame whatever the actor is doing, here a job that does not return.
func TestDeliverDoesNotWaitForTheActor(t *testing.T) {
	f := newExitFixture(t)
	h := f.h
	gone := problem(proto.CodeNotFound, "session closed")
	f.start()
	blocked, release := make(chan struct{}), make(chan struct{})
	require.That(t, h.post(func() { close(blocked); <-release }))
	<-blocked
	var order []int // the actor's
	taken, handled := make(chan bool, 1), make(chan []int, 1)
	go func() {
		ok := true
		for i := range maxParkedCalls {
			ok = h.deliver(f.p, proto.Frame{ID: uint64(i + 1)}, gone, func() {
				if order = append(order, i); i == maxParkedCalls-1 {
					handled <- slices.Clone(order)
				}
			}) && ok
		}
		taken <- h.deliver(f.p, proto.Frame{ID: 99, Method: proto.MethodSessionSubmit}, gone, func() { order = append(order, 99) }) && ok
	}()
	select {
	case ok := <-taken:
		require.That(t, ok, "a live actor refused delivery")
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("delivery waited for the actor")
	}
	got := f.replies()
	require.That(t, len(got) == 1 && got[99] != nil && got[99].Code == proto.CodeBusy && got[99].NotDelivered, "bound not enforced while the actor was blocked", got)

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
	require.That(t, !h.deliver(f.p, proto.Frame{ID: 100}, gone, func() {}), "request kept for an actor that ended")
}
