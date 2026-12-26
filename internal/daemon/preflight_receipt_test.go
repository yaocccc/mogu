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
	return driver.ExecutionPolicy{EOF: driver.FencedReleaseOnEOF, FenceCleanupFailure: true}
}

type preflightBinding struct {
	driver.Binding
	checked bool
}

func (d preflightDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.Fake.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	return &preflightBinding{Binding: b}, nil
}

func (b *preflightBinding) CheckNext(context.Context) error {
	if b.checked {
		return driver.ErrClosed
	}
	b.checked = true
	return driver.ErrBusy
}

func TestPiPreflightClosedReceipt(t *testing.T) {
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
			h.logicalID = logical.ID
			check := func(id string) {
				op, fresh, err := h.s.index.RegisterOperation(ctx, catalog.Operation{
					ID: id, LogicalID: h.logicalID, Route: "route", Intent: "next",
				}, []byte(id))
				require.That(t, err == nil && fresh, op, err)
				r.sending = &routeInput{op: op, member: catalog.NativeRef{Key: key, Instance: "worker"}}
				h.checkBoundNext(r.sending, w)
			}
			failed := func(id, reason string) {
				t.Helper()
				op, err := h.s.index.Operation(ctx, id)
				require.That(t, err == nil && op.State == "failed" && op.Reason == reason && op.Receipt == "", op, err)
				require.That(t, r.sending == nil && !r.hasDebt() && d.Counts().NativeSends == 0, d.Counts())
			}
			check("busy")
			nextCodexPost(t, h)()
			failed("busy", "writer_busy")

			// Race a fresh preflight result against EOF. Neither ordering
			// can revive the busy submission or authorize a native write.
			check("closing")
			closed := nextCodexPost(t, h)
			require.NoError(t, w.Close())
			eof := nextCodexPost(t, h)
			want := "writer_closed"
			if first == "CheckNext" {
				want = "writer_unavailable"
				closed()
				failed("closing", want)
				eof()
			} else {
				eof()
				closed()
			}
			for r.releasing(w) {
				nextCodexPost(t, h)()
			}
			require.That(t, r.writer == nil && len(r.pending) == 0, h.phase, r.pending)
			failed("busy", "writer_busy")
			failed("closing", want)
		})
	}
}
