//go:build linux

package daemon_test

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func recoveryPeer(t *testing.T, f fixture) *wire {
	return f.connect(t)
}

func recoveryDaemon(t testing.TB, cfg daemon.Config) (fixture, func()) {
	t.Helper()
	f, http := fixture{root: cfg.Cwd}.listen(t, cfg)
	f.agent = f.s.FileRoot()
	closed := false
	closeServer := func() {
		if !closed {
			closed = true
			if err := f.s.Close(); err != nil {
				t.Error(err)
			}
			http.Close()
		}
	}
	t.Cleanup(closeServer)
	return f, closeServer
}

func recoveryPiConfig(t *testing.T) daemon.Config {
	t.Helper()
	root, agent := fakePiHome(t)
	return daemon.Config{Token: "secret", Cwd: root, StateDir: filepath.Join(root, "state"), BackendConfigs: daemon.FixturePiBackend(agent, fixtureScript(t, fakeRPCScript)), NoPlanUsage: true}
}

func TestMultiBackendFailedCreateWire(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fixture")
	require.NoError(t, os.WriteFile(bin, []byte(delayedPi), 0700))
	f := setupWith(t, bin, func(c *daemon.Config) { c.NoPlanUsage = true; c.StateDir = filepath.Join(c.Cwd, "state") })
	writeJSON(t, filepath.Join(f.agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "m"}}}}})
	a := recoveryPeer(t, f)
	models := callResult[proto.ModelsPreviewResult](a, proto.MethodModelsPreview, nil)
	gate := filepath.Join(f.root, "gate")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	t.Cleanup(func() { _ = os.Remove(gate) })
	v := proto.SessionNewParams{RouteID: models.Routes[0].RouteID}
	id := a.send(proto.MethodSessionNew, v)
	// This fixture has saved the native history but has not returned a live
	// identity yet. Once released, it rejects the initial set_model command.
	waitFixtureMarker(t, 3*time.Second, "gated create", f.root, "waiting")
	require.NoError(t, os.Remove(gate))
	e := a.wait(id, nil)
	require.That(t, e != nil && e.Code == proto.CodeUnavailable && e.Reason == "creation_unconfirmed" && len(liveList(a)) == 0, e)
	idx, err := catalog.Open(filepath.Join(f.root, "state"), backend.IndexFormat())
	require.NoError(t, err)
	defer idx.Close()
	pending, err := idx.PendingCreates(t.Context())
	require.That(t, err == nil && len(pending) == 1 && pending[0].LogicalID != "", pending, err)
	ref := proto.OperationRef{OperationID: pending[0].OperationID}
	op, err := idx.Operation(t.Context(), ref.OperationID)
	require.That(t, err == nil && op.Kind == "create" && op.State == "create_unknown" && op.LogicalID == pending[0].LogicalID, op, err)
	for _, method := range []string{proto.MethodOperationsGet, proto.MethodOperationsAcknowledge} {
		if e := a.wait(a.send(method, ref), nil); e == nil || e.Code != proto.CodeNotFound {
			t.Errorf("%s: got %+v for internal creation, want not_found", method, e)
		}
	}
	after, err := idx.Operation(t.Context(), ref.OperationID)
	require.That(t, err == nil && after == op, "creation receipt changed", after, err)
}

func routedFakeConfig(t *testing.T, id, namespace string) (daemon.Config, *drivertest.Fake) {
	t.Helper()
	root := t.TempDir()
	fk := drivertest.New(drivertest.Config{Kind: "fake", Namespace: namespace, Models: []driver.Model{{Provider: "p", ID: "m"}}})
	return routeWireConfig(t, root, driver.Instance{ID: id, Kind: "fake", Driver: fk, Health: driver.Ready}), fk
}

func TestMultiBackendAcknowledgementKeepsWriterWire(t *testing.T) {
	cfg, fk := routedFakeConfig(t, "local", "live")
	f, _ := recoveryDaemon(t, cfg)
	a, b := recoveryPeer(t, f), recoveryPeer(t, f)
	models := callResult[proto.ModelsPreviewResult](a, proto.MethodModelsPreview, nil)
	r := models.Routes[0].RouteID
	opened := callResult[proto.SessionOpened](a, proto.MethodSessionNew, proto.SessionNewParams{RouteID: r})
	h := opened.Session
	entered, release := make(chan struct{}, 1), make(chan struct{})
	fk.Plan("lost", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: release, Err: io.ErrUnexpectedEOF}})
	v := proto.SubmitParams{OperationID: "lost", Session: h.Session, RouteID: r, Text: "one"}
	id := a.send(proto.MethodSessionSubmit, v)
	waitRouteSignal(t, entered, 2*time.Second, "not accepted")
	v.OperationID, v.Text = "later", "two"
	requireSubmitBusy(b, v)
	var op proto.OperationStatus
	close(release)
	e := a.wait(id, &op)
	require.That(t, e == nil && op.State == "unknown", op, e)
	b.call(proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "lost"}, &op)
	require.That(t, op.State == "acknowledged", op)
	refused := callResult[proto.OperationStatus](b, proto.MethodSessionSubmit, v)
	require.That(t, refused.State == "failed" && refused.NotDelivered && refused.Reason == "writer_busy", refused)
	require.That(t, callResult[proto.OperationStatus](b, proto.MethodOperationsGet, proto.OperationRef{OperationID: "later"}) == refused)
	v.OperationID, v.Text = "lost", "one"
	require.That(t, callResult[proto.OperationStatus](b, proto.MethodSessionSubmit, v) == op, "replay changed acknowledged receipt")
	b.fails(proto.CodeUnavailable, proto.MethodSessionClose, proto.SessionCloseParams{Session: h.Session})
	c := fk.Counts()
	require.That(t, c.NativeSends == 1 && c.AcceptedTurns == 1 && c.Writers == 1 && c.Stops == 0, "ack changed writer or input", c)
}

func TestMultiBackendNewSendAfterAmbiguousReceiptWire(t *testing.T) {
	cfg, fk := routedFakeConfig(t, "native", "store")
	f, stop := recoveryDaemon(t, cfg)
	a := recoveryPeer(t, f)
	models := callResult[proto.ModelsPreviewResult](a, proto.MethodModelsPreview, nil)
	v := proto.SessionNewParams{RouteID: models.Routes[0].RouteID, Cwd: cfg.Cwd}
	opened := callResult[proto.SessionOpened](a, proto.MethodSessionNew, v)
	if fk.Counts().Opened != 1 {
		t.Fatal(opened, fk.Counts())
	}
	entered := make(chan struct{}, 1)
	fk.Plan("uncertain", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: make(chan struct{})}})
	h := opened.Session
	send := proto.SubmitParams{Session: h.Session, RouteID: v.RouteID, OperationID: "uncertain", Text: "never repeat"}
	a.send(proto.MethodSessionSubmit, send)
	waitRouteSignal(t, entered, 2*time.Second, "native did not accept")
	stop()
	f, stop = recoveryDaemon(t, cfg)
	b := recoveryPeer(t, f)
	b.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: h.LogicalID}, &opened)
	require.That(t, opened.Session.LogicalID == h.LogicalID && opened.Session.NativeID == h.NativeID, h, opened)
	ref := proto.OperationRef{OperationID: send.OperationID}
	op := callResult[proto.OperationStatus](b, proto.MethodOperationsGet, ref)
	require.That(t, op.State == "unknown", op)
	for range 2 {
		b.call(proto.MethodOperationsAcknowledge, ref, &op)
		require.That(t, op.State == "acknowledged" && op.NativeReceipt == "" && op.LogicalID == h.LogicalID, op)
	}
	stop()
	f, _ = recoveryDaemon(t, cfg)
	b = recoveryPeer(t, f)
	b.call(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: h.LogicalID}, &opened)
	send.Session = opened.Session.Session
	meta := b.snapshot(send.Session).Meta
	require.That(t, len(meta.PendingOperations) == 0, "acknowledged operation is still business-pending", meta.PendingOperations)
	b.call(proto.MethodSessionSubmit, send, &op)
	require.That(t, op.State == "acknowledged", op)
	send.OperationID, send.Text = "fresh", "new input"
	next := callResult[proto.OperationStatus](b, proto.MethodSessionSubmit, send)
	require.That(t, next.State == "accepted" && next.OperationID == "fresh", next)
	require.That(t, callResult[proto.OperationStatus](b, proto.MethodSessionSubmit, send) == next)
	require.That(t, callResult[proto.OperationStatus](b, proto.MethodOperationsGet, ref) == op)
	sent := fk.Dispatches()
	require.That(t, len(sent) == 2 && sent[0].Text == "never repeat" && sent[1].Text == "new input", sent)
}
