package daemon

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestAskActorCancellation(t *testing.T) {
	for _, stage := range []string{"waiting", "handed_off"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := &handle{s: &Server{ctx: t.Context()}, done: make(chan struct{}), jobs: make(chan func())}
				defer close(h.done)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				called := false
				result := make(chan bool, 1)
				go func() {
					_, ok := askActor(ctx, h, func() bool { called = true; return true })
					result <- ok
				}()
				var job func()
				if stage == "handed_off" {
					job = <-h.jobs
				}
				synctest.Wait()
				cancel()
				synctest.Wait()
				select {
				case ok := <-result:
					require.That(t, !ok)
				default:
					t.Fatal("cancelled read stuck waiting for actor")
				}
				if job != nil {
					job()
				}
				require.That(t, !called, "started a cancelled read")
			})
		})
	}
}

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
	h.deliver(p, proto.Frame{ID: 1, Params: make([]byte, 64)}, nil, func() {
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

func startBlockedColdMutation(t *testing.T, s *Server) (*handle, func(), <-chan error, <-chan struct{}) {
	t.Helper()
	const logicalID = "logical-cold-mut"
	h := newHandle(s, "", s.cfg.Cwd)
	h.logicalID = logicalID
	h.availability = "available"
	require.NoError(t, s.startHandle(h))

	entered := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	// Register unblock after s.Close so LIFO cleanup releases a blocked worker
	// before Server.Close waits on handle goroutines if an assertion fails early.
	t.Cleanup(unblock)
	callbackDone := make(chan struct{})
	mutDone := make(chan error, 1)
	go func() {
		mutDone <- s.withLogicalMutation(t.Context(), catalog.Logical{ID: logicalID}, false, nil, func(nativeCommit) error {
			close(entered)
			<-release
			close(callbackDone)
			return errors.New("abort mutation")
		})
	}()

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("mutation did not enter worker")
	}

	// A missing handle would run the callback inline, outside the actor's workers.
	active, ok := askActor(t.Context(), h, func() bool {
		return h.routes.mutating() && !h.retired
	})
	require.That(t, ok && active, "mutation did not acquire the actor fence")
	s.mu.Lock()
	registered := s.byLogical[logicalID] == h
	s.mu.Unlock()
	require.That(t, registered, "cold handle was not registered during mutation")
	return h, unblock, mutDone, callbackDone
}

func TestColdMutationRetainsHandleWithoutLeakingLive(t *testing.T) {
	s, err := New(Config{Token: "test-token", Cwd: t.TempDir(), ColdGrace: time.Hour, NoPlanUsage: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	h, unblock, mutDone, _ := startBlockedColdMutation(t, s)
	phase, cold, mutating, retired := proto.Phase(""), true, false, true
	_, ok := askActor(t.Context(), h, func() bool {
		// Make the deadline due only after admission. The actor must ignore
		// expiry now and re-arm the overdue alarm when the mutation finishes.
		h.last = time.Now().Add(-s.cfg.ColdGrace)
		h.expire()
		h.state.NativeName = "updated-during-cold-mutation"
		h.publish()
		phase, cold, mutating, retired = h.phase, h.coldCandidate(), h.routes.mutating(), h.retired
		return true
	})
	require.That(t, ok, "cold handle retired while mutation was in progress")
	require.That(t, !retired && mutating && !cold && phase == proto.PhaseCold, phase, cold, mutating, retired)

	s.mu.Lock()
	liveCount := len(s.live)
	s.mu.Unlock()
	require.That(t, liveCount == 0, "cold handle leaked into sessions.live during mutation")

	unblock()
	select {
	case err := <-mutDone:
		require.That(t, err != nil && err.Error() == "abort mutation", err)
	case <-time.After(time.Second):
		t.Fatal("mutation did not finish")
	}

	// Once the mutation completes, ColdGrace resumes and retires the unwatched handle.
	select {
	case <-h.done:
	case <-time.After(time.Second):
		t.Fatal("cold handle did not retire after mutation cleared")
	}
}

func TestColdMutationCleanupUnblocksBlockedWorker(t *testing.T) {
	var mutDone <-chan error
	var callbackDone <-chan struct{}
	closed := false
	t.Run("early_return_unblocks_before_close", func(t *testing.T) {
		// Use a long ColdGrace so the unwatched handle cannot retire before
		// withLogicalMutation acquires actor ownership (h.ops.Go).
		s, err := New(Config{Token: "test-token", Cwd: t.TempDir(), ColdGrace: time.Hour, NoPlanUsage: true})
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = s.Close()
			closed = true
		})

		_, _, mutDone, callbackDone = startBlockedColdMutation(t, s)
		// Exit without calling unblock() to verify LIFO cleanup releases the
		// blocked worker before Server.Close waits on handle goroutines.
	})
	require.That(t, closed, "server did not close during subtest cleanup")
	select {
	case <-callbackDone:
	case <-time.After(time.Second):
		t.Fatal("blocked mutation callback did not unblock during cleanup")
	}
	select {
	case err := <-mutDone:
		require.That(t, err != nil, "expected aborted or closed mutation error during cleanup")
	case <-time.After(time.Second):
		t.Fatal("blocked mutation worker did not exit during cleanup")
	}
}
