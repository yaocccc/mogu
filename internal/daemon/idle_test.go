package daemon

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Drive real actor timers and the native proof barrier on a shared fake clock.
func startIdleWriter(t *testing.T, s *Server, hold bool) (*handle, *reviewIdleDriver) {
	t.Helper()
	h, d := reviewGuardHandle(t)
	h.s, h.state.Cwd = s, "" // no unrelated git queries
	if !hold {
		close(d.release)
	}
	s.wg.Add(1)
	go h.loop()
	synctest.Wait()
	return h, d
}

func checkIdleWriter(t *testing.T, h *handle, want proto.Phase, probing bool) {
	t.Helper()
	match, ok := askActor(t.Context(), h, func() bool { return h.phase == want && h.routes.idle.checking == probing })
	require.That(t, ok && match, "expected phase", want, "probing", probing)
}

func TestIdleLimitOldestFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		s := &Server{ctx: ctx, cfg: Config{IdleTimeout: 2 * time.Hour, MaxIdleInstances: 2, MinIdleDuration: time.Hour, ColdGrace: 3 * time.Hour}}
		defer func() { cancel(); s.wg.Wait() }()
		a, _ := startIdleWriter(t, s, false)
		time.Sleep(20 * time.Minute)
		b, _ := startIdleWriter(t, s, false)
		c, _ := startIdleWriter(t, s, false)
		time.Sleep(40*time.Minute - time.Nanosecond)
		synctest.Wait()
		checkIdleWriter(t, a, proto.PhaseLive, false)
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		checkIdleWriter(t, a, proto.PhaseCold, false)
		checkIdleWriter(t, b, proto.PhaseLive, false)
		checkIdleWriter(t, c, proto.PhaseLive, false)
		time.Sleep(30 * time.Minute)
		d, _ := startIdleWriter(t, s, false)
		checkIdleWriter(t, b, proto.PhaseCold, false)
		checkIdleWriter(t, c, proto.PhaseLive, false)
		checkIdleWriter(t, d, proto.PhaseLive, false)
		time.Sleep(50 * time.Minute)
		synctest.Wait()
		checkIdleWriter(t, c, proto.PhaseCold, false)
		checkIdleWriter(t, d, proto.PhaseLive, false)
	})
}

func TestIdlePressureRecheckedAfterProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		s := &Server{ctx: ctx, cfg: Config{IdleTimeout: 2 * time.Hour, MaxIdleInstances: 1, MinIdleDuration: time.Hour, ColdGrace: 3 * time.Hour}}
		defer func() { cancel(); s.wg.Wait() }()
		old, probe := startIdleWriter(t, s, true)
		time.Sleep(time.Hour)
		other, _ := startIdleWriter(t, s, false)
		checkIdleWriter(t, old, proto.PhaseLive, true)
		// A command publishes its busy state before the actor returns to
		// the select loop. Hold it there while the older proof completes.
		resume := make(chan struct{})
		defer close(resume)
		require.That(t, other.post(func() {
			other.inflight++
			other.publish()
			<-resume
		}))
		synctest.Wait()
		close(probe.release)
		synctest.Wait()
		checkIdleWriter(t, old, proto.PhaseLive, false)
	})
}

func TestIdlePressureCrossesTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		s := &Server{ctx: ctx, cfg: Config{IdleTimeout: 2 * time.Hour, MaxIdleInstances: 1, MinIdleDuration: time.Hour, ColdGrace: 3 * time.Hour}}
		defer func() { cancel(); s.wg.Wait() }()
		old, probe := startIdleWriter(t, s, true)
		time.Sleep(2*time.Hour - time.Second)
		other, _ := startIdleWriter(t, s, false)
		checkIdleWriter(t, old, proto.PhaseLive, true)
		time.Sleep(6 * time.Second) // the first check expired after the ordinary deadline
		synctest.Wait()
		close(probe.release)
		synctest.Wait()
		checkIdleWriter(t, old, proto.PhaseCold, false)
		checkIdleWriter(t, other, proto.PhaseLive, false)
	})
}

func TestIdlePressureSkipsUnconfirmedWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		s := &Server{ctx: ctx, cfg: Config{IdleTimeout: 2 * time.Hour, MaxIdleInstances: 2, MinIdleDuration: time.Hour, ColdGrace: 3 * time.Hour}}
		defer func() { cancel(); s.wg.Wait() }()
		old, _ := startIdleWriter(t, s, true)
		next, _ := startIdleWriter(t, s, false)
		time.Sleep(time.Hour)
		young, _ := startIdleWriter(t, s, false)
		checkIdleWriter(t, old, proto.PhaseLive, true)
		checkIdleWriter(t, next, proto.PhaseLive, false)
		time.Sleep(time.Minute) // virtual time: expire the blocked native query
		synctest.Wait()
		checkIdleWriter(t, old, proto.PhaseLive, false)
		checkIdleWriter(t, next, proto.PhaseCold, false)
		checkIdleWriter(t, young, proto.PhaseLive, false)
	})
}
