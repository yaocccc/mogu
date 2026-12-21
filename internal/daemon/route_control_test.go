//go:build linux

package daemon

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type controlDriver struct {
	*drivertest.Fake
	admitted, release chan struct{}
	dequeues          atomic.Int32
}

type controlBinding struct {
	driver.Binding
	d *controlDriver
}

func (d *controlDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.Fake.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	return &controlBinding{b, d}, nil
}

func (b *controlBinding) CompactWritten(ctx context.Context, _ string, written chan<- struct{}) error {
	close(written)
	close(b.d.admitted)
	select {
	case <-b.d.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *controlBinding) Dequeue(context.Context) (driver.QueueSnapshot, error) {
	b.d.dequeues.Add(1)
	return driver.QueueSnapshot{}, nil
}

func TestControlSlotRejectsDequeueDuringCompact(t *testing.T) {
	d := &controlDriver{
		Fake:     drivertest.New(drivertest.Config{Kind: "pi"}),
		admitted: make(chan struct{}),
		release:  make(chan struct{}),
	}
	// Run after the fixture has joined all writer operations, including any
	// withdrawal mistakenly deferred until compact completed.
	t.Cleanup(func() {
		calls := d.dequeues.Load()
		require.That(t, calls == 0, "native dequeue calls", calls)
	})
	f := newCatalogActor(t, d)
	h := f.h
	h.file = "" // address the catalog member without a file alias
	owner, err := h.s.backends.Writer(h.source)
	require.NoError(t, err)
	owner.Capabilities = driver.Capabilities{Compact: true, Dequeue: true}
	h.s.backends, err = driver.NewRegistry(owner)
	require.NoError(t, err)

	writer := h.routes.writer
	require.NoError(t, h.compactRoute(f.p, 1, proto.CompactParams{}))
	waitIndexedTitle(t, d.admitted, 3*time.Second, "compact never crossed the write barrier")
	held := h.routes.control
	require.That(t, held.phase == controlCompact && held.compact != nil)
	err = h.routeDequeue(f.p, 2)
	retained := h.routes.writer == writer && h.routes.control == held
	require.Thatf(t, errors.Is(err, driver.ErrBusy) && retained,
		"dequeue during compact: error=%v (want ErrBusy), compact retained=%t", err, retained)
	require.That(t, d.dequeues.Load() == 0, "native dequeue during compact")
	require.That(t, len(f.replies()) == 0, "reply before compact completed")

	close(d.release)
	nextCodexPost(t, h)()
	replies := f.replies()
	result, ok := replies[1]
	require.That(t, ok && result == nil && len(replies) == 1, replies)
	require.That(t, h.routes.control.phase == controlIdle && h.routes.writer == writer)
}
