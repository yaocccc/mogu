package daemon

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

type reviewIdleDriver struct {
	*drivertest.Fake
	entered, release chan struct{}
	firstProbe       sync.Once
	binding          driver.Binding
}
type reviewIdleBinding struct {
	driver.Binding
	d *reviewIdleDriver
}

func (d *reviewIdleDriver) Open(ctx context.Context, r driver.OpenRequest) (driver.Binding, error) {
	b, e := d.Fake.Open(ctx, r)
	if e != nil {
		return nil, e
	}
	d.binding = b
	return &reviewIdleBinding{b, d}, nil
}
func (b *reviewIdleBinding) ConfirmIdle(ctx context.Context) (bool, error) {
	b.d.firstProbe.Do(func() { close(b.d.entered) })
	select {
	case <-b.d.release:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}
func reviewGuardHandle(t *testing.T) (*handle, *reviewIdleDriver) {
	t.Helper()
	d := &reviewIdleDriver{Fake: drivertest.New(drivertest.Config{}), entered: make(chan struct{}), release: make(chan struct{})}
	r, e := driver.NewRegistry(driver.Instance{ID: "local", Kind: "fake", Driver: d, Health: driver.Ready})
	require.NoError(t, e)
	h := newHandle(&Server{ctx: t.Context()}, "", t.TempDir())
	h.phase = proto.PhaseLive
	h.routes.epoch = 1
	h.routes.writer, e = h.routes.controller.Open(t.Context(), r, "local", driver.OpenRequest{Epoch: 1, CWD: h.state.Cwd})
	require.NoError(t, e)
	w := h.routes.writer
	t.Cleanup(func() { _ = w.Close() })
	return h, d
}
func reviewGuardPost(t *testing.T, h *handle) {
	t.Helper()
	select {
	case cb := <-h.jobs:
		cb()
	case <-time.After(time.Second):
		t.Fatal("no actor callback")
	}
}

func TestPiDuplicateHistoryIdle(t *testing.T) {
	t.Parallel()
	for _, leaf := range []string{"current", "new"} {
		t.Run(leaf, func(t *testing.T) {
			d := &reviewIdleDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi"}), entered: make(chan struct{}), release: make(chan struct{})}
			reg, err := driver.NewRegistry(driver.Instance{ID: "local", Kind: "pi", Driver: d, Health: driver.Ready})
			require.NoError(t, err)
			h := newHandle(&Server{ctx: t.Context(), backends: reg}, "", t.TempDir())
			w, err := h.routes.controller.Open(t.Context(), reg, "local", driver.OpenRequest{Epoch: 1, CWD: h.state.Cwd})
			require.NoError(t, err)
			defer func() { close(h.done); _ = w.Close(); h.ops.Wait() }()
			h.routes.epoch, h.routes.writer, h.routes.tail = 1, w, "current"
			h.nativeRef = catalog.NativeRef{Instance: "local", Key: w.Source().Key}
			h.watchRoute(w)
			reviewGuardPost(t, h) // initial identity
			_, ok := h.routes.beginCloseProbe()
			require.That(t, ok, "rename probe not admitted")
			h.routes.nativeMutation.Store(true) // mutation owns the admission slot
			result := make(chan bool, 1)
			h.probeRouteIdle(t.Context(), nil, func(idle bool) { result <- idle })
			select {
			case <-d.entered:
			case <-time.After(time.Second):
				t.Fatal("no idle probe")
			}
			require.NoError(t, d.Emit(d.binding, driver.Event{Kind: driver.HistoryStable, ItemID: leaf}))
			reviewGuardPost(t, h)
			close(d.release)
			reviewGuardPost(t, h)
			require.That(t, <-result == (leaf == "current"), "wrong idle verdict for leaf", leaf)
		})
	}
}

func TestPanelUpdatesDuringSettlement(t *testing.T) {
	t.Parallel()
	h, d := reviewGuardHandle(t)
	w := h.routes.writer
	defer func() { close(h.done); _ = w.Close(); h.ops.Wait() }()
	h.watchRoute(w)
	reviewGuardPost(t, h) // initial identity
	h.beginRouteSettlement(w, driver.TurnCompleted)
	select {
	case <-d.entered:
	case <-time.After(time.Second):
		t.Fatal("no settlement probe")
	}
	panel := func(p driver.PanelUpdate) {
		require.NoError(t, d.Emit(d.binding, driver.Event{Kind: driver.StateUpdated, State: &driver.StateUpdate{Panel: &p}}))
		reviewGuardPost(t, h)
	}
	panel(driver.PanelUpdate{Kind: "status", Key: "clock", Text: "12:00"})
	close(d.release)
	reviewGuardPost(t, h)
	require.That(t, h.routes.settle == nil, "status invalidated idle settlement")
	h.s.cfg.IdleTimeout = time.Minute
	deadline := h.nextAlarm()
	panel(driver.PanelUpdate{Kind: "widget", Key: "info", Lines: []string{"done"}})
	require.That(t, !deadline.IsZero() && h.routes.idle.deadline.Equal(deadline), "widget reset idle timer")
	m := h.meta()
	require.That(t, m.Statuses["clock"] == "12:00" && len(m.Widgets) == 1)
	panel(driver.PanelUpdate{Kind: "status", Key: "clock", Text: "12:01"})
	panel(driver.PanelUpdate{Kind: "widget", Key: "info", Lines: []string{"next"}})
	require.That(t, m.Statuses["clock"] == "12:00" && m.Widgets[0].Lines[0] == "done", "panel update changed earlier snapshot")
	h.stopLiveDisplay(true)
	m = h.meta()
	require.That(t, len(m.Statuses) == 0 && len(m.Widgets) == 0, "retained panels after exit")
}

func TestWriterIdleDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _ := reviewGuardHandle(t)
		const idle = 30 * time.Minute
		h.s.cfg.IdleTimeout = idle
		want := time.Now().Add(idle)
		require.That(t, h.nextAlarm().Equal(want), "no idle deadline")
		time.Sleep(idle - time.Minute)
		p := &peer{}
		h.subs[p] = &transcriptWindow{}
		h.touch()
		require.That(t, h.nextAlarm().Equal(want), "subscription changed the deadline")
		h.removeSubscriber(p)
		h.touch()
		h.lastLeft()
		require.That(t, h.nextAlarm().Equal(want), "last unsubscribe changed the deadline")

		h.routes.turns = map[string][]catalog.Operation{"turn": {{ID: "op"}}}
		require.That(t, h.nextAlarm().IsZero(), "running turn retained the deadline")
		time.Sleep(idle + time.Minute)
		delete(h.routes.turns, "turn")
		require.That(t, h.nextAlarm().Equal(time.Now().Add(idle)), "did not wait a full interval after settlement")
	})
}

func TestIdleTimeoutRespectsPausedQueueAndDebt(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _ := reviewGuardHandle(t)
		const idle = 30 * time.Minute
		h.s.cfg.IdleTimeout = idle
		require.That(t, !h.nextAlarm().IsZero(), "idle writer had no initial alarm")

		// A paused queue with pending work suppresses idle release.
		j := &routeInput{op: catalog.Operation{ID: "queued-1", Intent: "next"}, bytes: 16}
		require.That(t, h.routes.queue.reserve(j), "queue reserve failed")
		h.routes.queue.appendReserved(j)
		h.routes.paused = true
		require.That(t, !h.neutralIdleCandidate() && h.nextAlarm().IsZero(), "paused queue allowed idle alarm")
		h.routes.queue.teardown()
		h.routes.paused = false
		require.That(t, h.neutralIdleCandidate() && h.nextAlarm().Equal(time.Now().Add(idle)), "clearing queue did not arm full idle interval")

		// Pending ledger retry debt also suppresses idle release until settled.
		h.routes.acceptedDebt = &acceptedDebt{op: catalog.Operation{ID: "debt-1"}}
		require.That(t, !h.neutralIdleCandidate() && h.nextAlarm().IsZero(), "acceptedDebt allowed idle alarm")
		h.routes.acceptedDebt = nil
		h.routes.terminalDebt = &terminalDebt{}
		require.That(t, !h.neutralIdleCandidate() && h.nextAlarm().IsZero(), "terminalDebt allowed idle alarm")
		h.routes.terminalDebt = nil
		require.That(t, h.neutralIdleCandidate() && h.nextAlarm().Equal(time.Now().Add(idle)), "clearing debt did not arm full idle interval")
	})
}

func TestRefreshPresentationDoesNotTriggerLifecycleTransitions(t *testing.T) {
	t.Parallel()
	h, d := reviewGuardHandle(t)
	defer func() {
		close(h.done)
		close(d.release)
		h.ops.Wait()
	}()
	h.routes.wasBusy = true
	h.routes.live.pausePreview = true
	j := &routeInput{op: catalog.Operation{ID: "queued-1", Intent: "next"}, bytes: 16}
	require.That(t, h.routes.queue.reserve(j), "queue reserve failed")
	h.routes.queue.appendReserved(j)
	defer h.routes.queue.teardown()

	// Pure presentation refreshes (e.g. git, toolViewWake, evidence cache)
	// must update the snapshot without starting settlement or mutating lifecycle state.
	h.state.Name = "refreshed-title"
	h.refreshPresentation()
	require.That(t, h.snapshot.Meta.Name == "refreshed-title", "snapshot not updated")
	require.That(t, h.routes.wasBusy && h.routes.live.pausePreview && h.routes.settle == nil,
		"presentation refresh triggered lifecycle transitions", h.routes.wasBusy, h.routes.live.pausePreview, h.routes.settle)

	// Full publish advances lifecycle transitions as expected.
	h.publish()
	require.That(t, !h.routes.wasBusy && !h.routes.live.pausePreview && h.routes.settle != nil,
		"publish did not advance lifecycle transitions")
}

func TestIdleProbeObservesActivityGeneration(t *testing.T) {
	t.Parallel()
	h, d := reviewGuardHandle(t)
	h.confirmNeutralIdle()
	select {
	case <-d.entered:
	case <-time.After(time.Second):
		t.Fatal("no idle probe")
	}
	h.routes.activity++ // native activity, same writer/epoch and no subscription change
	close(d.release)
	reviewGuardPost(t, h)
	require.That(t, !h.routes.idle.checking && !h.routes.closing(), "reclaimed after stale idle answer")
	h.ops.Wait()
}

func TestSettlementProbeOverlappingActivity(t *testing.T) {
	t.Parallel()
	h, d := reviewGuardHandle(t)
	r := &h.routes
	r.turns = map[string][]catalog.Operation{"": {{ID: "first"}}}
	h.beginRouteSettlement(r.writer, driver.TurnCompleted)
	select {
	case <-d.entered:
	case <-time.After(time.Second):
		t.Fatal("no idle probe")
	}
	// An unrelated edge cannot change the original outcome or start a
	// parallel probe. Its activity invalidates the outstanding idle result.
	p := r.settle
	r.activity++
	h.beginRouteSettlement(r.writer, driver.TurnFailed)
	require.That(t, r.settle == p && p.inFlight && p.outcome == driver.TurnCompleted && p.operation == "first" && h.nextMustQueue())
	close(d.release)
	reviewGuardPost(t, h)
	h.ops.Wait()
	require.That(t, r.settle == p && !p.inFlight && p.retryChan() != nil)
	require.That(t, len(r.turns[""]) == 1 && !h.currentRouteOperation("first") && h.nextMustQueue())
}

func TestAbortFenceWhileTurnEnds(t *testing.T) {
	t.Parallel()
	h, d := reviewGuardHandle(t)
	r := &h.routes
	r.turns = map[string][]catalog.Operation{"one": {{ID: "first"}}}
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 1)}
	h.abortRouteWriter(p, sessionCall{ref: proto.SessionRef{Operation: "first"}})
	delete(r.turns, "one") // terminal event wins the race with StopChecked
	require.That(t, h.routeAdmissionBusy() && !r.paused, "next escaped the temporary stop fence")
	reviewGuardPost(t, h) // stale guard
	require.That(t, h.routeAdmissionBusy(), "released before StopChecked left the writer")
	r.paused = true // an independent pause while stop is in flight
	reviewGuardPost(t, h)
	h.ops.Wait()
	require.That(t, !h.routeAdmissionBusy() && r.paused && d.Counts().Stops == 0, "stale abort changed another pause")
}

// Holding a place on the actor does not prove the compaction was admitted
// by execution. In particular there is no native turn to interrupt yet.
func TestAbortBeforeCompactAdmission(t *testing.T) {
	t.Parallel()
	h, d := reviewGuardHandle(t)
	p := &peer{ctx: t.Context(), out: make(chan outgoing, 1)}
	h.routes.control = routeControl{phase: controlCompact, compact: &compactRequest{peer: p, id: 1}}
	h.abortRouteWriter(p, sessionCall{Frame: proto.Frame{ID: 2}})
	reviewGuardPost(t, h) // check the exact operation on the actor
	reviewGuardPost(t, h) // finish the abort
	h.ops.Wait()
	var frame proto.Frame
	require.NoError(t, json.Unmarshal((<-p.out).data, &frame))
	require.That(t, frame.ID == 2 && frame.Error != nil && frame.Error.Reason == "stale_operation" &&
		d.Counts().Stops == 0 && !h.routes.stopping && !h.routes.paused, frame, d.Counts())
}

func TestAbortAdmissionTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, d := reviewGuardHandle(t)
		r := &h.routes
		r.sending = &routeInput{
			op:       catalog.Operation{ID: "first", State: "send_attempting"},
			dispatch: dispatchAwaitReceipt, admitted: make(chan struct{}),
		}
		p := &peer{ctx: t.Context(), out: make(chan outgoing, 1)}
		h.abortRouteWriter(p, sessionCall{})
		select {
		case cb := <-h.jobs:
			cb()
		case <-time.After(time.Minute):
			close(r.sending.admitted)
			reviewGuardPost(t, h)
			t.Fatal("abort waited indefinitely for admission")
		}
		h.ops.Wait()
		require.That(t, !r.stopping && r.paused && r.sending != nil && d.Counts().Stops == 0, "timeout lost send protection or called stop")
	})
}

func TestAbortBeforeFirstAckAfterUnkeyedEnd(t *testing.T) {
	t.Parallel()
	for _, guarded := range []bool{true, false} {
		h, d := reviewGuardHandle(t)
		r := &h.routes
		r.sending = &routeInput{
			op:       catalog.Operation{ID: "first", State: "send_attempting"},
			dispatch: dispatchAwaitReceipt, admitted: make(chan struct{}),
		}
		close(r.sending.admitted) // Stop may proceed, but the ACK is still outstanding.
		p := &peer{ctx: t.Context(), out: make(chan outgoing, 1)}
		var ref proto.SessionRef
		if guarded {
			ref = proto.SessionRef{BindingEpoch: &r.epoch, Operation: "first"}
		}
		h.abortRouteWriter(p, sessionCall{ref: ref})
		// watchRoute records even an unsuccessful unkeyed Pi end before ACK.
		r.earlyEnd = map[string]driver.TurnOutcome{"": driver.TurnFailed}
		if guarded {
			reviewGuardPost(t, h)
		}
		reviewGuardPost(t, h)
		h.ops.Wait()
		var reply proto.Frame
		require.NoError(t, json.Unmarshal((<-p.out).data, &reply))
		if guarded {
			require.That(t, reply.Error != nil && reply.Error.Reason == "stale_operation" && !r.paused && d.Counts().Stops == 0, reply, d.Counts())
		} else {
			require.That(t, reply.Error == nil && r.paused && d.Counts().Stops == 1, reply, d.Counts())
		}
		_, retained := r.earlyEnd[""]
		require.That(t, retained && !r.stopping, "lost early settlement evidence or stranded abort fence")
	}
}

func TestAbortRechecksFrozenTurn(t *testing.T) {
	t.Parallel()
	h, d := reviewGuardHandle(t)
	h.routes.turns = map[string][]catalog.Operation{"one": {{ID: "first"}}}
	check := h.stopGuard(h.routes.writer, proto.SessionRef{BindingEpoch: &h.routes.epoch, Operation: "first"})
	delete(h.routes.turns, "one")
	h.routes.turns["two"] = []catalog.Operation{{ID: "second"}}
	done := make(chan error, 1)
	go func() { done <- h.routes.writer.StopChecked(t.Context(), check) }()
	reviewGuardPost(t, h)
	e := <-done
	if er, ok := e.(*proto.Error); !ok || er.Reason != "stale_operation" || d.Counts().Stops != 0 {
		t.Fatal(e, d.Counts())
	}
}

func TestHandoffActivityGuard(t *testing.T) {
	t.Parallel()
	// Stats-only StateUpdated never invalidates idle or handoff activity.
	var b sessionBinding
	act, hact := b.activity, b.handoffActivity
	require.That(t, !b.recordActivity(driver.Event{
		Kind:  driver.StateUpdated,
		State: &driver.StateUpdate{Stats: &view.Stats{Total: 100}},
	}, ""))
	require.That(t, b.activity == act && b.handoffActivity == hact && b.handoffActivityValid(act, hact, "e1"))

	// A single HistoryStable confirming the exact leaf read by handoff keeps
	// handoff valid while still incrementing idle activity.
	require.That(t, b.recordActivity(driver.Event{Kind: driver.HistoryStable, ItemID: "e1"}, ""))
	require.That(t, b.activity == act+1)
	require.That(t, b.handoffActivityValid(act, hact, "e1"))
	require.That(t, !b.handoffActivityValid(act, hact, "e2"))
	require.That(t, !b.handoffActivityValid(act, hact, ""))

	// Any second event or non-HistoryStable event invalidates the handoff read.
	require.That(t, b.recordActivity(driver.Event{Kind: driver.TurnStarted}, "e1"))
	require.That(t, !b.handoffActivityValid(act, hact, "e1"))
}

func TestReceiptRetryBackoffCurve(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var s Server
		base := s.receiptRetryDelay()
		require.That(t, base == time.Second, base)
		require.That(t, s.routeControlTimeout() == 5*time.Second, s.routeControlTimeout())
		var b retryBackoff
		for _, want := range []time.Duration{
			1 * time.Second,
			2 * time.Second,
			4 * time.Second,
			8 * time.Second,
			10 * time.Second,
			10 * time.Second,
		} {
			start := time.Now()
			b.backoff(base, 10*base)
			<-b.retryChan()
			require.That(t, time.Since(start) == want, time.Since(start), want)
		}
	})
}
