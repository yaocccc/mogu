package daemon

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestAttachCreationSynchronizesAvailabilityAndLogicalID(t *testing.T) {
	s, err := New(Config{Token: "test-token", Cwd: t.TempDir(), NoPlanUsage: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	creator := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 8)}

	h := newHandle(s, "", s.cfg.Cwd)
	h.creation = &sessionCreation{instance: "inst", cwd: s.cfg.Cwd, creator: creator}
	h.phase = proto.PhaseLive
	require.NoError(t, s.startHandle(h))

	// Concurrently read h.logicalID and h.availability through the server registry
	// while the actor attaches creation metadata. Must never race or observe a
	// published byLogical entry with empty availability.
	const logicalID = "logical-race-check"
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			s.mu.Lock()
			found := s.byLogical[logicalID]
			var av, lid string
			if found != nil {
				av = found.availability
				lid = found.logicalID
			}
			s.mu.Unlock()
			if found != nil {
				require.That(t, lid == logicalID && av == "available", lid, av)
			}
			_ = s.handleAccessContext(ctx, creator, h, proto.MethodSessionSubscribe)
		}
	})

	ok := h.post(func() {
		h.attachCreation(catalog.Logical{ID: logicalID})
	})
	require.That(t, ok)
	// Synchronize with actor after attachCreation completed.
	_, ok = askActor(ctx, h, func() bool { return h.availability == "available" })
	require.That(t, ok)

	close(done)
	wg.Wait()
}

func TestStartHandleRunsOnStartBeforeJobsAndDelivered(t *testing.T) {
	s, err := New(Config{Token: "test-token", Cwd: t.TempDir(), NoPlanUsage: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	started := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	var order []string
	record := func(step string) {
		mu.Lock()
		order = append(order, step)
		mu.Unlock()
	}

	h := newHandle(s, "", s.cfg.Cwd)
	h.onStart = func() {
		close(started)
		<-release
		record("onStart")
	}
	require.NoError(t, s.startHandle(h))
	<-started

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 8)}

	// Race both a delivered request (h.arrived) and a posted job (h.jobs)
	// against onStart before releasing it.
	deliveredDone := make(chan struct{})
	h.deliver(p, 1, 64, nil, func() {
		record("delivered")
		close(deliveredDone)
	})

	jobDone := make(chan struct{})
	go func() {
		h.post(func() {
			record("job")
			close(jobDone)
		})
	}()
	time.Sleep(10 * time.Millisecond)
	close(release)

	select {
	case <-deliveredDone:
	case <-time.After(time.Second):
		t.Fatal("delivered call did not run")
	}
	select {
	case <-jobDone:
	case <-time.After(time.Second):
		t.Fatal("posted job did not run")
	}

	mu.Lock()
	defer mu.Unlock()
	require.That(t, len(order) == 3 && order[0] == "onStart", order)
}

func TestHandleLoopAlarmReuse(t *testing.T) {
	s, err := New(Config{Token: "test-token", Cwd: t.TempDir(), ColdGrace: 40 * time.Millisecond, NoPlanUsage: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	h := newHandle(s, "", s.cfg.Cwd)
	require.NoError(t, s.startHandle(h))

	// Interleave actor wakeups that push out ColdGrace via touch(), verifying
	// the reused timer resets without firing early.
	for range 5 {
		time.Sleep(15 * time.Millisecond)
		retired, ok := askActor(t.Context(), h, func() bool {
			h.touch()
			return h.retired
		})
		require.That(t, ok && !retired, "handle retired early while touched")
	}

	// Disarm the timer by adding a subscriber, wait past ColdGrace, then
	// remove the subscriber via a raw delete (bypassing lastLeft) so ColdGrace
	// re-arms the reused timer and expires cleanly.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 4)}
	_, ok := askActor(t.Context(), h, func() bool {
		h.subs[p] = &transcriptWindow{}
		return true
	})
	require.That(t, ok)
	time.Sleep(60 * time.Millisecond)
	retired, ok := askActor(t.Context(), h, func() bool {
		delete(h.subs, p)
		h.touch()
		return h.retired
	})
	require.That(t, ok && !retired, "handle retired while subscribed")

	// Now let the re-armed reused timer expire and retire the handle.
	select {
	case <-h.done:
	case <-time.After(time.Second):
		t.Fatal("handle did not retire after reused ColdGrace timer expired")
	}
}
