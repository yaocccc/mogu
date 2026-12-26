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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

func TestColdViewGraceAndReopenTimers(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		s := &Server{
			ctx:       ctx,
			cancel:    cancel,
			cfg:       Config{ColdGrace: time.Minute},
			handles:   map[string]*handle{},
			files:     map[string]*handle{},
			byLogical: map[string]*handle{},
			peers:     map[*peer]bool{},
		}
		defer func() { cancel(); s.wg.Wait() }()

		// Unwatched cold view lives only for ColdGrace, then retires.
		h1 := newHandle(s, "", "")
		require.NoError(t, s.startHandle(h1))
		synctest.Wait()
		time.Sleep(time.Minute - time.Nanosecond)
		synctest.Wait()
		retired, ok := askActor(ctx, h1, func() bool { return h1.retired })
		require.That(t, ok && !retired, "cold view retired before ColdGrace")
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		<-h1.done

		// Watched cold view survives past ColdGrace; a disconnect waits for
		// reconnect grace, while an explicit unsubscribe retires at once.
		h2 := newHandle(s, "", "")
		require.NoError(t, s.startHandle(h2))
		synctest.Wait()
		p1 := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 8)}
		p2 := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 8)}
		_, ok = askActor(ctx, h2, func() bool {
			h2.subs[p1] = &transcriptWindow{}
			return true
		})
		require.That(t, ok)
		time.Sleep(3 * time.Minute)
		synctest.Wait()
		retired, ok = askActor(ctx, h2, func() bool { return h2.retired })
		require.That(t, ok && !retired, "watched cold view expired")

		// Disconnect removes subscriber without lastLeft: survives within ColdGrace.
		_, ok = askActor(ctx, h2, func() bool {
			h2.removeSubscriber(p1)
			h2.touch()
			return true
		})
		require.That(t, ok)
		time.Sleep(30 * time.Second)
		synctest.Wait()
		_, ok = askActor(ctx, h2, func() bool {
			h2.subs[p2] = &transcriptWindow{}
			return true
		})
		require.That(t, ok, "cold view retired during reconnect grace")
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		retired, ok = askActor(ctx, h2, func() bool { return h2.retired })
		require.That(t, ok && !retired, "reconnected cold view expired")

		// Explicit unsubscribe drops the unwatched cold view immediately.
		_, ok = askActor(ctx, h2, func() bool {
			h2.removeSubscriber(p2)
			h2.lastLeft()
			return true
		})
		require.That(t, ok)
		synctest.Wait()
		<-h2.done
	})
}

func TestUnsubscribeRespectsIdleTimeoutTimers(t *testing.T) {
	t.Parallel()
	t.Run("disabled_and_disconnect", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			s := &Server{ctx: ctx, cfg: Config{IdleTimeout: 0, ColdGrace: time.Minute}}
			defer func() { cancel(); s.wg.Wait() }()
			h, _ := startIdleWriter(t, s, false)
			p := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 4)}
			_, ok := askActor(ctx, h, func() bool {
				h.subs[p] = &transcriptWindow{}
				h.removeSubscriber(p)
				h.lastLeft()
				return true
			})
			require.That(t, ok)
			time.Sleep(5 * time.Hour)
			synctest.Wait()
			checkIdleWriter(t, h, proto.PhaseLive, false)
		})
	})
	t.Run("busy_time_excluded_from_idle", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			s := &Server{ctx: ctx, cfg: Config{IdleTimeout: time.Hour, ColdGrace: 10 * time.Hour}}
			defer func() { cancel(); s.wg.Wait() }()
			h, _ := startIdleWriter(t, s, false)
			p := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 4)}
			_, ok := askActor(ctx, h, func() bool {
				h.subs[p] = &transcriptWindow{}
				h.inflight++
				h.publish()
				h.removeSubscriber(p)
				h.lastLeft()
				return true
			})
			require.That(t, ok)
			// Busy past multiple idle intervals must not reclaim the writer.
			time.Sleep(3 * time.Hour)
			synctest.Wait()
			checkIdleWriter(t, h, proto.PhaseLive, false)

			// Settling starts a full IdleTimeout window from now.
			_, ok = askActor(ctx, h, func() bool {
				h.inflight--
				h.publish()
				return true
			})
			require.That(t, ok)
			time.Sleep(time.Hour - time.Nanosecond)
			synctest.Wait()
			checkIdleWriter(t, h, proto.PhaseLive, false)
			time.Sleep(time.Nanosecond)
			synctest.Wait()
			checkIdleWriter(t, h, proto.PhaseCold, false)
		})
	})
}
