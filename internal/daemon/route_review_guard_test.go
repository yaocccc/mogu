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

type delayedHistoryDriver struct{ *reviewIdleDriver }

func (delayedHistoryDriver) ExecutionPolicy() driver.ExecutionPolicy {
	return driver.ExecutionPolicy{DelayedHistoryStable: true}
}

func TestPiDuplicateHistoryIdle(t *testing.T) {
	for _, leaf := range []string{"current", "new"} {
		t.Run(leaf, func(t *testing.T) {
			d := &reviewIdleDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi"}), entered: make(chan struct{}), release: make(chan struct{})}
			reg, err := driver.NewRegistry(driver.Instance{ID: "local", Kind: "pi", Driver: delayedHistoryDriver{d}, Health: driver.Ready})
			require.NoError(t, err)
			h := newHandle(&Server{ctx: t.Context(), backends: reg}, "", t.TempDir())
			w, err := h.routes.controller.Open(t.Context(), reg, "local", driver.OpenRequest{Epoch: 1, CWD: h.state.Cwd})
			require.NoError(t, err)
			defer func() { close(h.done); _ = w.Close(); h.ops.Wait() }()
			h.routes.epoch, h.routes.writer, h.routes.tail = 1, w, "current"
			h.coldMember = catalog.Member{Instance: "local", Key: w.Source().Key}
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
	h, d := reviewGuardHandle(t)
	w := h.routes.writer
	defer func() { close(h.done); _ = w.Close(); h.ops.Wait() }()
	h.watchRoute(w)
	reviewGuardPost(t, h) // initial identity
	h.beginRouteSettlement(w, "", true)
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
	h, d := reviewGuardHandle(t)
	r := &h.routes
	r.turns = map[string][]catalog.Operation{"": {{ID: "first"}}}
	h.beginRouteSettlement(r.writer, "", true)
	select {
	case <-d.entered:
	case <-time.After(time.Second):
		t.Fatal("no idle probe")
	}
	// A newer edge queues behind the outstanding probe; its activity
	// invalidates the old idle result even with the same writer and epoch.
	r.activity++
	r.turns[""] = append(r.turns[""], catalog.Operation{ID: "second"})
	h.beginRouteSettlement(r.writer, "", true)
	p := r.settle
	require.That(t, p != nil && p.probe == probeInFlight && p.next != nil && p.next.probe == probePending)
	close(d.release)
	reviewGuardPost(t, h)
	h.ops.Wait()
	require.That(t, r.settle == p && p.probe == probeBackoff && p.retryChan() != nil)
	require.That(t, p.next != nil && p.next.probe == probePending && p.next.retry == nil && len(r.turns[""]) == 2)
	require.That(t, p.ids["first"] && !p.ids["second"] && !p.next.ids["first"] && p.next.ids["second"])
}

func TestAbortFenceWhileTurnEnds(t *testing.T) {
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
		r.earlyEnd = map[string]bool{"": false}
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
