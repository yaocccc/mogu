//go:build linux

package daemon_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func reviewHandoff(t *testing.T, e edgeFixture) (proto.SessionMeta, uint64) {
	m := openEdgePi(e)
	e.submit(m.Session, e.pi, "warm", "warm", m.SelectionVersion, "accepted")
	e.await(t, "warm", "completed")
	v := e.pick(m.Session, e.cx, m.SelectionVersion)
	e.submit(m.Session, e.cx, "switch", "switch", v, "accepted")
	e.await(t, "switch", "completed")
	return m, v
}
func TestCodexSteerCompletionBeforeAck(t *testing.T) {
	e := legacyQueueEdgeFixture(t)
	m, v := reviewHandoff(t, e)
	path := filepath.Join(e.cxHome, "fixture.json")
	writeJSON(t, path, map[string]any{"holdTurn": true, "completeBeforeSteerAck": true})
	e.submit(m.Session, e.cx, "held", "held", v, "accepted")
	writeJSON(t, path, map[string]any{"completeBeforeSteerAck": true})
	callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: m.Session, OperationID: "steer", Intent: "steer", RouteID: e.cx, ExpectedSelectionVersion: &v, Text: "steer"})
	e.await(t, "steer", "completed")
	e.await(t, "held", "completed")
	e.submit(m.Session, e.cx, "after", "after", v, "accepted")
	e.await(t, "after", "completed")
	require.That(t, e.cxCount(t, "turn/start") == 3 && e.cxCount(t, "turn/steer") == 1, "native send count")
}
func TestSharedTurnSettlementRetries(t *testing.T) {
	e := queueEdgeFixture(t)
	daemon.InstallReviewFault(e.s, "root", "completed")
	daemon.InstallReviewFault(e.s, "steer", "completed")
	path := filepath.Join(e.cxHome, "fixture.json")
	writeJSON(t, path, map[string]any{"holdTurn": true, "completeBeforeSteerAck": true, "holdSteerAck": true})
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionNew, proto.SessionNewParams{RouteID: e.cx, CreationID: "create", Cwd: e.root})
	h, v := o.Session.Session, o.Session.SelectionVersion
	e.submit(h, e.cx, "root", "first", v, "accepted")
	b := recoveryPeer(t, e.fixture)
	params := proto.SubmitParams{Session: h, OperationID: "steer", Text: "steer", Intent: "steer", RouteID: e.cx, ExpectedSelectionVersion: &v}
	r := b.send(proto.MethodSessionSubmit, params)
	// Wait for durable settlement of the first operation while the steer RPC
	// is still waiting for its ACK. This isn't dependent on actor scheduling.
	e.await(t, "root", "completed")
	require.NoError(t, os.WriteFile(filepath.Join(e.cxHome, "release-steer-ack"), nil, 0600))
	if err := b.wait(r, nil); err != nil {
		t.Fatal(err)
	}
	e.await(t, "steer", "completed")
	b.call(proto.MethodSessionSubmit, params, nil)
	writeJSON(t, path, map[string]any{})
	e.submit(h, e.cx, "after", "after", v, "accepted")
	e.await(t, "after", "completed")
	require.That(t, e.cxCount(t, "turn/start") == 2 && e.cxCount(t, "turn/steer") == 1, "duplicate send")
}
func TestColdVerifiedTimelineSubmit(t *testing.T) {
	e := legacyQueueEdgeFixture(t)
	m, v := reviewHandoff(t, e)
	e.stop()
	e.fixture, e.stop = recoveryDaemon(t, e.cfg)
	e.w = recoveryPeer(t, e.fixture)
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID})
	snap := e.w.snapshot(o.Session.Session)
	require.That(t, !snap.Meta.ReadOnly && snap.Meta.Phase == proto.PhaseCold && snap.Meta.BindingEpoch == 0, snap.Meta)
	e.submit(o.Session.Session, e.cx, "cold-next", "cold-next", v, "accepted")
	e.await(t, "cold-next", "completed")
	s := e.w.until(o.Session.Session, 3*time.Second, func(s proto.Snapshot) bool {
		return slices.ContainsFunc(s.Items, func(it view.Item) bool { return it.Text == "cold-next" })
	})
	seg := map[string]string{}
	for _, it := range s.Items {
		if it.Role == "user" {
			seg[it.Text] = it.SegmentID
		}
	}
	require.That(t, seg["cold-next"] != "" && seg["cold-next"] == seg["switch"] && seg["warm"] != seg["cold-next"], seg)
	e.stop()
	// Remove only this fixture's active native history. A verified sealed
	// prefix is not a writable entry point past a missing open segment.
	files := edgeFileSet(t, filepath.Join(e.cxHome, "fixture-threads"))
	require.That(t, len(files) == 1, files)
	require.NoError(t, os.Remove(files[0]))
	e.fixture, e.stop = recoveryDaemon(t, e.cfg)
	e.w = recoveryPeer(t, e.fixture)
	// The startup scan marks the removed member unavailable concurrently with
	// this open. A reader built from the older membership is refused with
	// binding_changed (reopen from current evidence); nothing else is tolerated.
	var gap proto.Snapshot
	waitFor(t, 5*time.Second, "reopen once discovery has seen the removal", func() bool {
		er := e.w.wait(e.w.send(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID}), &o)
		if er == nil {
			er = e.w.wait(e.w.send(proto.MethodSessionSubscribe, proto.SessionRef{Session: o.Session.Session}), &gap)
		}
		require.That(t, er == nil || (er.Code == proto.CodeUnavailable && er.Reason == "binding_changed"), er)
		return er == nil
	})
	if !gap.Meta.ReadOnly || gap.Meta.Phase != proto.PhaseCold || !slices.ContainsFunc(gap.Items, func(it view.Item) bool { return it.HistoryGap != "" }) {
		t.Fatal(gap.Meta)
	}
}
func TestCheckpointBarrierReverification(t *testing.T) {
	for _, queued := range []bool{false, true} {
		t.Run(map[bool]string{true: "resume", false: "empty"}[queued], func(t *testing.T) {
			e := legacyQueueEdgeFixture(t)
			arm := daemon.InstallCheckpointFailure(e.s)
			m, v := reviewHandoff(t, e)
			path := filepath.Join(e.cxHome, "fixture.json")
			writeJSON(t, path, map[string]any{"requests": []string{"command"}})
			e.submit(m.Session, e.cx, "edge", "edge", v, "accepted")
			s := e.w.until(m.Session, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
			if queued {
				e.submit(m.Session, e.cx, "after", "after", v, "queued")
			}
			writeJSON(t, path, map[string]any{})
			arm()
			edgeAnswer(e.w, m.Session, s.Meta.Dialogs[0])
			e.await(t, "edge", "completed")
			require.That(t, e.w.snapshot(m.Session).Meta.Error == "history_checkpoint_unverified", "missing barrier")
			method := proto.MethodSessionSubmit
			var params any = proto.SubmitParams{Session: m.Session, OperationID: "after", Text: "after", RouteID: e.cx, ExpectedSelectionVersion: &v, Intent: "next"}
			if queued {
				method = proto.MethodSessionResumePending
				params = proto.SessionRef{Session: m.Session}
			}
			arm()
			er := e.w.wait(e.w.send(method, params), nil)
			require.That(t, er != nil && er.Reason == "history_checkpoint_unverified" && e.cxCount(t, "turn/start") == 2, er)
			e.w.call(method, params, nil)
			e.await(t, "after", "completed")
			require.That(t, e.cxCount(t, "turn/start") == 3, "extra send")
		})
	}
}
func TestHandledReceiptRetries(t *testing.T) {
	for _, mode := range []string{"pi-accepted", "pi-completed", "controller-completed"} {
		t.Run(mode, func(t *testing.T) {
			var e edgeFixture
			var m proto.SessionMeta
			if mode == "controller-completed" {
				e, m = controllerPi(t)
			} else {
				e = queueEdgeFixture(t)
				m = openEdgePi(e)
			}
			state := "completed"
			if mode == "pi-accepted" {
				state = "accepted"
			}
			daemon.InstallReviewFault(e.s, "handled", state)
			v := m.SelectionVersion
			params := proto.SubmitParams{Session: m.Session, OperationID: "handled", Intent: "next", RouteID: e.pi, ExpectedSelectionVersion: &v, Text: "/fixture-handled"}
			_ = e.w.wait(e.w.send(proto.MethodSessionSubmit, params), nil)
			e.await(t, "handled", "completed")
			e.w.call(proto.MethodSessionSubmit, params, nil)
			_, calls := e.piCalls(t)
			require.That(t, slices.Equal(calls, []string{"/fixture-handled"}), calls)
		})
	}
}

func TestLegacyPiStopPreconditions(t *testing.T) {
	e := queueEdgeFixture(t)
	old := e.connect(t)
	info := old.create()
	m := e.w.snapshot(info.Session).Meta
	require.That(t, m.LogicalID == "", "expected anonymous Pi handle")
	wrong := m.BindingEpoch + 1
	for _, negotiated := range []bool{false, true} {
		w := old
		if negotiated {
			w.call(proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}, nil)
		}
		for _, method := range []string{proto.MethodSessionClose, proto.MethodSessionAbort} {
			for _, tc := range []struct {
				params any
				reason string
			}{{map[string]any{"session": m.Session, "force": true, "bindingEpoch": wrong}, "stale_binding"}, {map[string]any{"session": m.Session, "force": true, "operation": "old"}, "stale_operation"}} {
				er := w.wait(w.send(method, tc.params), nil)
				require.That(t, er != nil && er.Reason == tc.reason, method, er)
			}
		}
	}
	if s := old.snapshot(m.Session); s.Meta.Phase != proto.PhaseLive {
		t.Fatal(s.Meta)
	}
}

func TestPresentationBurstUsesCache(t *testing.T) {
	e := queueEdgeFixture(t)
	m := openEdgePi(e)
	e.submit(m.Session, e.pi, "stream", "/fixture-hold", m.SelectionVersion, "accepted")
	waitFor(t, time.Second, "presentation cache", func() bool {
		ready, n := daemon.PresentationBurst(e.s, m.Session)
		require.That(t, !ready || n == 0, n)
		return ready
	})
}

type reviewCloseDriver struct {
	*drivertest.Fake
	entered  chan struct{}
	release  chan struct{}
	failOnce bool
}
type reviewCloseBinding struct {
	driver.Binding
	driver.LiveCatalog
	d *reviewCloseDriver
}

func (d *reviewCloseDriver) Open(ctx context.Context, r driver.OpenRequest) (driver.Binding, error) {
	b, e := d.Fake.Open(ctx, r)
	if e != nil {
		return b, e
	}
	return &reviewCloseBinding{b, b.(driver.LiveCatalog), d}, nil
}
func (b *reviewCloseBinding) Close() error {
	select {
	case b.d.entered <- struct{}{}:
	default:
	}
	<-b.d.release
	if b.d.failOnce {
		b.d.failOnce = false
		return errors.New("sensitive native fixture failure")
	}
	return b.Binding.Close()
}
func TestForceCloseDoesNotBlockSubscriber(t *testing.T) {
	cwd := t.TempDir()
	d := &reviewCloseDriver{drivertest.New(drivertest.Config{Kind: "fake", Namespace: "scope", Models: []driver.Model{{Provider: "p", ID: "m"}}}), make(chan struct{}, 1), make(chan struct{}), true}
	reg, err := driver.NewRegistry(driver.Instance{ID: "local", Kind: "fake", Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	f, _ := recoveryDaemon(t, daemon.Config{Token: "secret", Cwd: cwd, StateDir: filepath.Join(cwd, "state"), Backends: reg, NoPlanUsage: true})
	released := false
	defer func() {
		if !released {
			close(d.release)
		}
	}()
	a, b, c := recoveryPeer(t, f), recoveryPeer(t, f), recoveryPeer(t, f)
	pv := callResult[proto.ModelsPreviewResult](a, proto.MethodModelsPreview, nil)
	route := pv.Routes[0].RouteID
	o := callResult[proto.SessionOpened](a, proto.MethodSessionNew, proto.SessionNewParams{Cwd: cwd, RouteID: route, CreationID: "c"})
	h := o.Session.Session
	v := a.snapshot(h).Meta.SelectionVersion
	c.snapshot(h)
	entered := make(chan struct{}, 1)
	d.Plan("one", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: make(chan struct{})}})
	params := proto.SubmitParams{Session: h, RouteID: route, Intent: "next", OperationID: "one", ExpectedSelectionVersion: &v, Text: "once"}
	ack := a.send(proto.MethodSessionSubmit, params)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no write")
	}
	closeID := b.send(proto.MethodSessionClose, proto.SessionCloseParams{Session: h, Force: true})
	select {
	case <-d.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no close")
	}
	if s := c.snapshot(h); s.Meta.SwitchState != "unknown" && s.Meta.SwitchState != "blocked" {
		t.Fatal(s.Meta)
	}
	var op proto.OperationStatus
	if e := a.wait(ack, &op); e != nil || op.State != "unknown" {
		t.Fatal(op, e)
	}
	params.OperationID = "other"
	er := c.wait(c.send(proto.MethodSessionSubmit, params), nil)
	require.That(t, er != nil && er.Reason == "binding_closing", er)
	close(d.release)
	released = true
	if e := b.wait(closeID, nil); e == nil || e.Reason != "cleanup_pending" {
		t.Fatal(e)
	}
	if e := c.wait(c.send(proto.MethodSessionSubmit, params), nil); e == nil || e.Reason != "binding_closing" {
		t.Fatal(e)
	}
	b.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h, Force: true}, nil)
	if d.Counts().NativeSends != 1 {
		t.Fatal(d.Counts())
	}
}
