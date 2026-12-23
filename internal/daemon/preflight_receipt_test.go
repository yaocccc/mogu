package daemon

import (
	"context"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type preflightDriver struct{ *drivertest.Fake }

func (preflightDriver) ExecutionPolicy() driver.ExecutionPolicy {
	return driver.ExecutionPolicy{DeferNextSelection: true, EOF: driver.FencedReleaseOnEOF, FenceCleanupFailure: true}
}

type preflightBinding struct {
	driver.Binding
	retried bool
}

func (d preflightDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.Fake.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	return &preflightBinding{Binding: b}, nil
}

func (b *preflightBinding) CheckNext(context.Context) error {
	if b.retried {
		return driver.ErrClosed
	}
	b.retried = true
	return driver.ErrBusy
}

func TestPiNextRetryClosedReceipt(t *testing.T) {
	for _, first := range []string{"CheckNext", "EOF"} {
		t.Run(first, func(t *testing.T) {
			ctx := t.Context()
			d := preflightDriver{drivertest.New(drivertest.Config{Kind: "pi", Namespace: "test"})}
			reg, err := driver.NewRegistry(driver.Instance{ID: "worker", Kind: "pi", Driver: d, Health: driver.Ready})
			require.NoError(t, err)
			index, err := catalog.Open("", backend.IndexFormat())
			require.NoError(t, err)
			t.Cleanup(func() { _ = index.Close() })
			h := newHandle(&Server{ctx: ctx, backends: reg, index: index, ledger: index}, "", t.TempDir())
			r := &h.routes
			w, err := r.controller.Open(ctx, reg, "worker", driver.OpenRequest{Epoch: 1, CWD: h.state.Cwd})
			require.NoError(t, err)
			t.Cleanup(func() {
				close(h.done)
				_ = w.Close()
				h.ops.Wait()
			})
			r.writer, r.epoch, r.writerInstance, h.phase = w, 1, "worker", proto.PhaseLive
			r.presentation.read = evidenceLoading // keep presentation reads off the actor mailbox
			h.watchRoute(w)
			nextCodexPost(t, h)() // IdentityReady
			key := w.Source().Key
			logical, _, err := index.Observe(ctx, "worker", driver.Metadata{Key: key, CWD: h.state.Cwd})
			require.NoError(t, err)
			logical, err = index.SelectRoute(ctx, logical.ID, "route", "", 0)
			require.NoError(t, err)
			h.logicalID = logical.ID
			input := func(id string) *routeInput {
				op := catalog.Operation{ID: id, LogicalID: logical.ID, Route: "route", Intent: "next", Version: logical.SelectionVersion}
				return &routeInput{op: op, member: catalog.NativeRef{Key: key, Instance: "worker"}, bytes: int64(len(id))}
			}
			head := input("head")
			head.op, _, err = index.RegisterOperation(ctx, head.op, []byte("head"))
			require.NoError(t, err)
			r.sending = head
			h.checkBoundNext(head, w)
			nextCodexPost(t, h)() // busy: reserve and queue for retry
			require.That(t, r.queue.len() == 1 && r.queue.head() == head && head.op.State == "queued", head.op)
			h.clearPreflightRetry()
			r.sending = r.queue.pop()
			h.checkBoundNext(head, w)
			later := input("later")
			require.NoError(t, h.registerInput(ctx, later, []byte("later")))
			require.That(t, later.op.State == "queued", later.op)
			// Capture both actor jobs before delivering either result.
			closed := nextCodexPost(t, h)
			require.NoError(t, w.Close())
			eof := nextCodexPost(t, h)
			if first == "CheckNext" {
				closed()
				require.That(t, r.paused && r.sending == nil, "retry not paused before EOF", head.op)
				h.retryPreflight()
				eof()
			} else {
				eof()
				closed()
			}
			for r.releasing(w) {
				nextCodexPost(t, h)()
			}
			h.retryPreflight()
			h.pumpRoute()
			require.That(t, r.writer == nil && r.paused && r.sending == nil && d.Counts().NativeSends == 0, h.phase, d.Counts())
			require.That(t, r.queue.len() == 2 && r.queue.head() == head && r.queue.waiting[1] == later, head.op, later.op)
			require.That(t, r.queue.bytes == head.bytes+later.bytes && h.s.queueMemory.Load() == r.queue.bytes, r.queue.bytes)
			for _, j := range r.queue.waiting {
				op, err := index.Operation(ctx, j.op.ID)
				require.NoError(t, err)
				require.That(t, op == j.op && op.State == "queued" && op.Reason == "" && op.Receipt == "", op)
			}
		})
	}
}
