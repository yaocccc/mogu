//go:build linux

package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// readFixture drives the mailbox by hand, like exitFixture. Its requests each
// read the index before they answer, and the test decides when a read returns.
type readFixture struct {
	*exitFixture
	gone    error
	reads   atomic.Int32
	entered chan struct{}
	held    chan struct{}
	release func() // lets every read return, also when the test fails
	handled []string
	answer  chan struct{}
}

func newReadFixture(t *testing.T) *readFixture {
	t.Helper()
	f := &readFixture{exitFixture: newExitFixture(t), gone: problem(proto.CodeNotFound, "session closed"),
		entered: make(chan struct{}, 64), held: make(chan struct{}), answer: make(chan struct{}, 64)}
	f.release = sync.OnceFunc(func() { close(f.held) })
	t.Cleanup(f.release)
	return f
}

// request delivers a request that records which of the fixture's reads it
// used, and gives the actor its turn.
func (f *readFixture) request(id uint64) {
	f.deliver(id)
	f.arrived()
}

func (f *readFixture) deliver(id uint64) bool {
	call := sessionCall{Frame: proto.Frame{ID: id}, gone: f.gone}
	var run func()
	run = func() {
		n, ok := offActor(f.h, f.p, call, run, func(context.Context) int32 {
			n := f.reads.Add(1)
			f.entered <- struct{}{}
			select {
			case <-f.held:
			case <-time.After(5 * time.Second):
				f.release() // it runs where the test cannot release it: fail without more waiting
			}
			return n
		})
		if ok {
			f.handled = append(f.handled, fmt.Sprintf("request %d used read %d", id, n))
			f.answer <- struct{}{}
		}
	}
	return f.h.deliver(f.p, proto.Frame{ID: id}, f.gone, run)
}

func (f *readFixture) reading() { f.await("no read of the index began", f.entered) }

func (f *readFixture) await(what string, c <-chan struct{}) {
	f.t.Helper()
	select {
	case <-c:
	case <-time.After(5 * time.Second):
		f.t.Fatal(what)
	}
}

// returned runs the job with which a read reports back to the actor.
func (f *readFixture) returned() {
	f.t.Helper()
	select {
	case job := <-f.h.jobs:
		f.event(job)
	case <-time.After(5 * time.Second):
		f.t.Fatal("a read never reported back to the actor")
	}
}

// reply waits for the reply to one request.
func (f *readFixture) reply(id uint64) *proto.Error {
	f.t.Helper()
	for {
		select {
		case msg := <-f.p.out:
			var frame proto.Frame
			require.NoError(f.t, json.Unmarshal(msg.data, &frame))
			if frame.Event == "" && frame.ID == id {
				return frame.Error
			}
		case <-time.After(5 * time.Second):
			f.t.Fatalf("request %d got no reply", id)
		}
	}
}

// The actor must not wait for a request's index read, or the next frame for
// the session holds the connection. Requests still keep their order, and a
// result is used only if the actor's state is the one it was read for.
func TestIndexReadOffTheActor(t *testing.T) {
	t.Run("free actor, ordered requests", func(t *testing.T) {
		f := newReadFixture(t)
		f.request(1)
		f.reading()
		f.request(2)
		f.request(3)
		require.That(t, len(f.handled) == 0, "handled before the first read returned", f.handled)
		f.release()
		for range 3 {
			f.returned()
		}
		require.That(t, fmt.Sprint(f.handled) == "[request 1 used read 1 request 2 used read 2 request 3 used read 3]",
			"requests behind an index read lost their order or read twice", f.handled)
	})
	t.Run("stale result", func(t *testing.T) {
		f := newReadFixture(t)
		f.request(1)
		f.reading()
		// Anything else the actor handles may change what the read was for.
		f.event(func() {})
		f.release()
		f.returned()
		require.That(t, fmt.Sprint(f.handled) == "[request 1 used read 2]", "a result read before another event was used", f.handled)
	})
	// A client chooses its request IDs and may repeat one. A result is still
	// only for the request that read it, even if that request ends on its
	// repeat without using it.
	t.Run("result of another request", func(t *testing.T) {
		f := newReadFixture(t)
		call := sessionCall{Frame: proto.Frame{ID: 1}, gone: f.gone}
		repeated := false
		var first func()
		first = func() {
			if repeated {
				return
			}
			repeated = true
			offActor(f.h, f.p, call, first, func(context.Context) int32 {
				f.entered <- struct{}{}
				select {
				case <-f.held:
				case <-time.After(5 * time.Second):
				}
				return -1
			})
		}
		f.h.deliver(f.p, proto.Frame{ID: 1}, f.gone, first)
		f.arrived()
		f.reading()
		f.request(1)
		f.release()
		f.returned()
		require.That(t, len(f.handled) == 0, "a request used what another request read", f.handled)
		f.returned()
		require.That(t, fmt.Sprint(f.handled) == "[request 1 used read 1]", "the second request did not read for itself", f.handled)
	})
	// A repeat can consume its result and immediately start another read.
	// Cleanup of the first repeat must not release a request behind the second.
	t.Run("nested read on repeat", func(t *testing.T) {
		f := newReadFixture(t)
		call := sessionCall{Frame: proto.Frame{ID: 1}, gone: f.gone}
		var first, second func()
		var order []int
		second = func() {
			if n, ok := offActor(f.h, f.p, call, second, func(context.Context) int { return 2 }); ok {
				order = append(order, n)
			}
		}
		first = func() {
			if n, ok := offActor(f.h, f.p, call, first, func(context.Context) int { return 1 }); ok {
				order = append(order, n)
				second()
			}
		}
		f.exitFixture.request(1, 1, f.gone, first)
		f.exitFixture.request(2, 1, f.gone, func() { order = append(order, 3) })
		f.returned()
		require.That(t, fmt.Sprint(order) == "[1]", "repeat lost the nested read", order)
		f.returned()
		require.That(t, fmt.Sprint(order) == "[1 2 3]", "nested read reused the prior result or lost ordering", order)
	})
	t.Run("read returns during graceful exit", func(t *testing.T) {
		f := newReadFixture(t)
		f.request(1)
		f.reading()
		f.exitFixture.request(2, 1, f.gone, func() { f.handled = append(f.handled, "second") })
		f.release()
		result := f.callback()
		f.h.releaseRouteWriter(releaseGraceful, func(err error) {
			require.NoError(t, err)
			f.handled = append(f.handled, "closed")
		})
		f.event(result)
		require.That(t, len(f.handled) == 0, "read bypassed graceful exit", f.handled)
		f.exited()
		for len(f.handled) < 3 {
			f.event(f.callback()) // EOF can precede the new read's completion.
		}
		require.That(t, f.handled[0] == "closed" && f.handled[2] == "second" &&
			f.handled[1] == fmt.Sprintf("request 1 used read %d", f.reads.Load()) && f.reads.Load() > 1,
			"exit replayed an old read or released requests out of order", f.handled)
	})
	// The cases above count events by hand. The loop must count the same way,
	// or every result would be read again on the actor.
	t.Run("running actor", func(t *testing.T) {
		f := newReadFixture(t)
		h := f.h
		f.start()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
			settled, ok := askActor(f.p.ctx, h, func() bool { return h.gitSeen == h.gitAsked })
			require.That(t, ok && time.Now().Before(deadline), "the handle's own start-up events did not end")
			if settled {
				break
			}
		}
		require.That(t, f.deliver(1))
		f.reading()
		require.That(t, f.deliver(2))
		f.release()
		f.await("the first request was not handled", f.answer)
		f.await("the request behind it was not handled", f.answer)
		got, _ := askActor(f.p.ctx, h, func() string { return fmt.Sprint(f.handled) })
		require.That(t, got == "[request 1 used read 1 request 2 used read 2]", "the loop made a result stale or lost the order", got)
	})
	t.Run("bounded", func(t *testing.T) {
		f := newReadFixture(t)
		f.request(1)
		f.reading()
		for id := uint64(2); id < 2+maxParkedCalls; id++ {
			f.request(id)
		}
		f.request(99)
		e := f.reply(99)
		require.That(t, e != nil && e.Code == proto.CodeBusy, "kept more requests than the bound", e)
		f.release()
		for range 1 + maxParkedCalls {
			f.returned()
		}
		require.That(t, len(f.handled) == 1+maxParkedCalls && int(f.reads.Load()) == 1+maxParkedCalls,
			"a kept request was dropped or made a read stale", len(f.handled), f.reads.Load())
	})
	t.Run("session gone", func(t *testing.T) {
		f := newReadFixture(t)
		f.request(1)
		f.reading()
		f.request(2)
		// The loop ends: it answers what waited, and takes no more jobs.
		f.h.dropParked()
		close(f.h.done)
		f.release()
		for _, id := range []uint64{2, 1} {
			e := f.reply(id)
			require.That(t, e != nil && e.Code == proto.CodeNotFound, "request lost with its session", id, e)
		}
		require.That(t, len(f.handled) == 0, "request handled after the session ended", f.handled)
	})
}
