//go:build linux

package daemon_test

import (
	"context"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type commandOpenGate struct {
	*drivertest.Fake
	entered, release chan struct{}
}

func (d *commandOpenGate) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	if req.Resume == nil {
		return d.Fake.Open(ctx, req)
	}
	close(d.entered)
	select {
	case <-d.release:
		return nil, driver.ErrUnavailable
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// A cold explicit command query may fail to resume its writer. There is no
// running turn that could ever wake a submission queued behind that query.
func TestNoInputQueuedBehindCommandOpen(t *testing.T) {
	t.Parallel()
	cwd := t.TempDir()
	d := &commandOpenGate{drivertest.New(drivertest.Config{Kind: "test", Namespace: "commands", Models: []driver.Model{{Provider: "p", ID: "m"}}}),
		make(chan struct{}), make(chan struct{})}
	f, _ := recoveryDaemon(t, routeWireConfig(t, cwd, driver.Instance{
		ID: "native", Kind: "test", Health: driver.Ready, Driver: d, Capabilities: driver.Capabilities{Commands: true},
	}))
	w := recoveryPeer(t, f)
	r := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, nil).Routes[0]
	o := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{CreationID: "original", RouteID: r.RouteID, Cwd: cwd})
	ref := proto.SessionRef{Session: o.Session.Session}
	w.snapshot(ref.Session)
	w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: ref.Session, Force: true}, nil)
	cold := w.snapshot(ref.Session).Meta
	require.That(t, cold.Phase == proto.PhaseCold && d.Counts().Writers == 0, cold, d.Counts())
	listing := w.send(proto.MethodSessionCommands, ref)
	waitRouteSignal(t, d.entered, 2*time.Second, "command source did not attempt resume")
	v := localInput(cold, r.RouteID, "input", "keep my draft")
	var receipt proto.OperationStatus
	err := w.wait(w.send(proto.MethodSessionSubmit, v), &receipt)
	close(d.release)
	listErr := w.wait(listing, nil)
	require.That(t, listErr != nil && err != nil && err.Code == proto.CodeBusy, receipt, err, listErr)
	w.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: "input"})
	require.That(t, d.Counts().NativeSends == 0 && d.Counts().Writers == 0, d.Counts())
}
