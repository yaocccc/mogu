//go:build linux

package daemon_test

import (
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func recoveryPeer(t *testing.T, f fixture) *wire {
	w := f.connect(t)
	w.call(proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}, nil)
	return w
}

func legacyRecoveryDaemon(t testing.TB, cfg daemon.Config) (fixture, func()) {
	return recoveryDaemon(t, daemon.LegacyTransfers(cfg))
}

func recoveryDaemon(t testing.TB, cfg daemon.Config) (fixture, func()) {
	t.Helper()
	s, err := daemon.New(cfg)
	require.NoError(t, err)
	http := httptest.NewServer(s.LocalHandler())
	closed := false
	closeServer := func() {
		if !closed {
			closed = true
			if err := s.Close(); err != nil {
				t.Error(err)
			}
			http.Close()
		}
	}
	t.Cleanup(closeServer)
	return fixture{s: s, root: cfg.Cwd, agent: cfg.AgentDir, url: "ws" + strings.TrimPrefix(http.URL, "http") + proto.WSPath}, closeServer
}

func TestMultiBackendPiCreationReplayWire(t *testing.T) {
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	t.Setenv("HOME", root)
	t.Setenv("MOGU_TEST_DIR", root)
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	bin, err := filepath.Abs("../../tests/fake_rpc.py")
	require.NoError(t, err)
	cfg := daemon.Config{Token: "secret", Cwd: root, AgentDir: agent, StateDir: filepath.Join(root, "state"), Pi: bin, NoPlanUsage: true}
	f, stop := recoveryDaemon(t, cfg)
	writeJSON(t, filepath.Join(agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "fixture-model"}, map[string]any{"id": "fixture-second"}}}}})
	a, b := recoveryPeer(t, f), recoveryPeer(t, f)
	var models proto.ModelsPreviewResult
	a.call(proto.MethodModelsPreview, nil, &models)
	require.That(t, len(models.Routes) == 2, models)
	v := proto.SessionNewParams{CreationID: "create-pi", RouteID: models.Routes[0].RouteID}
	var original, replay proto.SessionOpened
	first := a.send(proto.MethodSessionNew, v)
	v.Cwd = root + "/."
	duplicate := b.send(proto.MethodSessionNew, v)
	if e := a.wait(first, &original); e != nil {
		t.Fatal(e)
	}
	if e := b.wait(duplicate, &replay); e != nil {
		t.Fatal(e)
	}
	if original.Session.Session != replay.Session.Session || original.Session.NativeID != replay.Session.NativeID || starts(t, root) != 1 {
		t.Fatal(original, replay)
	}
	changed := v
	changed.Cwd = filepath.Join(root, "missing")
	b.fails(proto.CodeConflict, proto.MethodSessionNew, changed)
	changed = v
	changed.Thinking = "something-different"
	b.fails(proto.CodeConflict, proto.MethodSessionNew, changed)
	changed = v
	changed.RouteID = models.Routes[1].RouteID
	b.fails(proto.CodeConflict, proto.MethodSessionNew, changed)
	var op proto.OperationStatus
	a.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: v.CreationID}, &op)
	require.That(t, op.State == "bound" && op.LogicalID == original.Session.LogicalID, op, original)
	stop()
	f, _ = recoveryDaemon(t, cfg)
	b = recoveryPeer(t, f)
	b.call(proto.MethodSessionNew, v, &replay)
	if replay.Session.LogicalID != original.Session.LogicalID || replay.Session.NativeID != original.Session.NativeID || replay.Session.Session == original.Session.Session || starts(t, root) != 1 {
		t.Fatal("replay should cold open the same logical/native identity", original, replay)
	}
	b.fails(proto.CodeConflict, proto.MethodSessionNew, changed)
}

func TestMultiBackendFailedCreateReplayWire(t *testing.T) {
	f := delayedFixture(t)
	writeJSON(t, filepath.Join(f.agent, "models.json"), map[string]any{"providers": map[string]any{"test": map[string]any{"models": []any{map[string]any{"id": "m"}}}}})
	a, b := recoveryPeer(t, f), recoveryPeer(t, f)
	var models proto.ModelsPreviewResult
	a.call(proto.MethodModelsPreview, nil, &models)
	gate := filepath.Join(f.root, "gate")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	t.Cleanup(func() { _ = os.Remove(gate) })
	v := proto.SessionNewParams{CreationID: "reject-settings", RouteID: models.Routes[0].RouteID}
	id := a.send(proto.MethodSessionNew, v)
	// This fixture has saved the native history but has not returned a live
	// identity yet. Once released, it rejects the initial set_model command.
	waitFor(t, 3*time.Second, "gated create", func() bool { _, e := os.Stat(filepath.Join(f.root, "waiting")); return e == nil })
	duplicate := b.send(proto.MethodSessionNew, v)
	require.NoError(t, os.Remove(gate))
	for _, e := range []*proto.Error{a.wait(id, nil), b.wait(duplicate, nil), b.wait(b.send(proto.MethodSessionNew, v), nil)} {
		require.That(t, e != nil && e.Code == proto.CodeUnavailable && e.Reason == "creation_unconfirmed", e)
	}
	var op proto.OperationStatus
	b.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: v.CreationID}, &op)
	require.That(t, op.State == "create_unknown" && op.LogicalID != "" && len(liveList(b)) == 0, op)
}

func TestMultiBackendAcknowledgementKeepsWriterWire(t *testing.T) {
	root := t.TempDir()
	fk := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "live", Models: []driver.Model{{Provider: "p", ID: "m"}}})
	reg, err := driver.NewRegistry(driver.Instance{ID: "local", Kind: "fake", Driver: fk, Health: driver.Ready})
	require.NoError(t, err)
	f, _ := recoveryDaemon(t, daemon.Config{Token: "secret", Cwd: root, StateDir: filepath.Join(root, "state"), Backends: reg, NoPlanUsage: true})
	a, b := recoveryPeer(t, f), recoveryPeer(t, f)
	var models proto.ModelsPreviewResult
	a.call(proto.MethodModelsPreview, nil, &models)
	var opened proto.SessionOpened
	r := models.Routes[0].RouteID
	a.call(proto.MethodSessionNew, proto.SessionNewParams{CreationID: "live", RouteID: r}, &opened)
	h := opened.Session
	entered, release := make(chan struct{}, 1), make(chan struct{})
	fk.Plan("lost", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: release, Err: io.ErrUnexpectedEOF}})
	v := proto.SubmitParams{OperationID: "lost", Session: h.Session, RouteID: r, ExpectedSelectionVersion: &h.SelectionVersion, Intent: "next", Text: "one"}
	id := a.send(proto.MethodSessionSubmit, v)
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("not accepted")
	}
	v.OperationID, v.Text = "later", "two"
	var op proto.OperationStatus
	b.call(proto.MethodSessionSubmit, v, &op)
	require.That(t, op.State == "queued", op)
	close(release)
	if e := a.wait(id, &op); e != nil || op.State != "unknown" {
		t.Fatal(op, e)
	}
	b.call(proto.MethodOperationsAcknowledge, proto.OperationRef{OperationID: "lost"}, &op)
	require.That(t, op.State == "acknowledged", op)
	b.fails(proto.CodeUnavailable, proto.MethodSessionResumePending, proto.SessionRef{Session: h.Session})
	b.call(proto.MethodOperationsGet, proto.OperationRef{OperationID: "later"}, &op)
	require.That(t, op.State == "queued", op)
	b.call(proto.MethodSessionCancelPending, proto.OperationRef{Session: h.Session, OperationID: "later"}, &op)
	require.That(t, op.State == "cancelled", op)
	b.fails(proto.CodeUnavailable, proto.MethodSessionClose, proto.SessionCloseParams{Session: h.Session})
	if c := fk.Counts(); c.NativeSends != 1 || c.AcceptedTurns != 1 || c.Writers != 1 || c.Stops != 0 {
		t.Fatal("ack changed writer, lock or input", c)
	}
}

func TestMultiBackendAcknowledgementFenceWire(t *testing.T) {
	root := t.TempDir()
	fk := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "store", Models: []driver.Model{{Provider: "p", ID: "m"}}})
	reg, err := driver.NewRegistry(driver.Instance{ID: "native", Kind: "fake", Driver: fk, Health: driver.Ready})
	require.NoError(t, err)
	cfg := daemon.Config{Token: "secret", Cwd: root, StateDir: filepath.Join(root, "state"), Backends: reg, NoPlanUsage: true}
	f, stop := recoveryDaemon(t, cfg)
	a, b := recoveryPeer(t, f), recoveryPeer(t, f)
	var models proto.ModelsPreviewResult
	a.call(proto.MethodModelsPreview, nil, &models)
	v := proto.SessionNewParams{CreationID: "create", RouteID: models.Routes[0].RouteID, Cwd: root}
	// Concurrent equivalent creates have one dispatch and share a handle.
	i, j := a.send(proto.MethodSessionNew, v), b.send(proto.MethodSessionNew, v)
	var original, opened proto.SessionOpened
	if e := a.wait(i, &original); e != nil {
		t.Fatal(e)
	}
	if e := b.wait(j, &opened); e != nil {
		t.Fatal(e)
	}
	if original.Session != opened.Session || fk.Counts().Opened != 1 {
		t.Fatal(original, opened, fk.Counts())
	}
	changed := v
	changed.Thinking = "different"
	b.fails(proto.CodeConflict, proto.MethodSessionNew, changed)
	entered := make(chan struct{}, 1)
	fk.Plan("uncertain", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: make(chan struct{})}})
	h := opened.Session
	send := proto.SubmitParams{Session: h.Session, RouteID: v.RouteID, ExpectedSelectionVersion: &h.SelectionVersion, OperationID: "uncertain", Intent: "next", Text: "never repeat"}
	a.send(proto.MethodSessionSubmit, send)
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("native did not accept")
	}
	stop()
	f, stop = recoveryDaemon(t, cfg)
	b = recoveryPeer(t, f)
	b.call(proto.MethodSessionNew, v, &opened)
	require.That(t, opened.Session.LogicalID == h.LogicalID && opened.Session.NativeID == h.NativeID, h, opened)
	ref := proto.OperationRef{OperationID: send.OperationID}
	var op proto.OperationStatus
	b.call(proto.MethodOperationsGet, ref, &op)
	require.That(t, op.State == "unknown", op)
	for range 2 {
		b.call(proto.MethodOperationsAcknowledge, ref, &op)
		require.That(t, op.State == "acknowledged" && op.NativeReceipt == "" && op.LogicalID == h.LogicalID, op)
	}
	stop()
	f, _ = recoveryDaemon(t, cfg)
	b = recoveryPeer(t, f)
	b.call(proto.MethodSessionNew, v, &opened)
	send.Session = opened.Session.Session
	meta := b.snapshot(send.Session).Meta
	require.That(t, len(meta.PendingOperations) == 0, "acknowledged operation is still business-pending", meta.PendingOperations)
	b.call(proto.MethodSessionSubmit, send, &op)
	require.That(t, op.State == "acknowledged", op)
	b.fails(proto.CodeUnavailable, proto.MethodSessionResumePending, proto.SessionRef{Session: send.Session})
	send.OperationID = "fresh"
	b.fails(proto.CodeUnavailable, proto.MethodSessionSubmit, send)
	b.fails(proto.CodeNotFound, proto.MethodOperationsGet, proto.OperationRef{OperationID: "fresh"})
	if c := fk.Counts(); c.Opened != 1 || c.Writers != 0 || c.NativeSends != 1 || c.AcceptedTurns != 1 {
		t.Fatal("acknowledgement reused, unlocked or resent", c)
	}
}
