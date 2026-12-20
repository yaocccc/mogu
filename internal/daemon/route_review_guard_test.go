package daemon

import (
	"context"
	"encoding/json"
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
	return &reviewIdleBinding{b, d}, nil
}
func (b *reviewIdleBinding) ConfirmIdle(ctx context.Context) (bool, error) {
	close(b.d.entered)
	select {
	case <-b.d.release:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}
func reviewGuardHandle(t *testing.T) (*handle, *reviewIdleDriver) {
	t.Helper()
	d := &reviewIdleDriver{drivertest.New(drivertest.Config{}), make(chan struct{}), make(chan struct{})}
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
	require.That(t, !h.checking && h.routes.closing == nil && h.routes.releasing == nil, "reclaimed after stale idle answer")
	h.ops.Wait()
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
	h.routes.compact = &compactRequest{peer: p, id: 1}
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
		r.sending = &routeInput{op: catalog.Operation{ID: "first", State: "send_attempting"}, admitted: make(chan struct{})}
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
		r.sending = &routeInput{op: catalog.Operation{ID: "first", State: "send_attempting"}}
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
