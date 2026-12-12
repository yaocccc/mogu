package daemon

import (
	"context"
	"testing"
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
