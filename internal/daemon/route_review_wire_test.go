//go:build linux

package daemon_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func reviewHandoff(t *testing.T, e edgeFixture) proto.SessionMeta {
	m := e.warmPi(t, "warm", "warm")
	e.awaitPublished(t, m.Session)
	draft := callResult[proto.SessionHandoffResult](e.w, proto.MethodSessionHandoff, proto.SessionHandoffParams{Session: m.Session, TargetBackend: "cx"})
	next := e.newEdgeSession(e.cx, "review-cx")
	e.submitCompleted(t, next.Session, e.cx, "switch", draft.Text+"switch")
	return coldEdge(t, e, next.LogicalID)
}
func TestCodexSteerCompletionBeforeAck(t *testing.T) {
	e := queueEdgeFixture(t)
	m := reviewHandoff(t, e)
	path := filepath.Join(e.cxHome, "fixture.json")
	writeJSON(t, path, map[string]any{"holdTurn": true, "completeBeforeSteerAck": true})
	// The fake reads holdTurn after the start ACK. Let the steer itself
	// complete the held turn before it acknowledges the steer.
	e.submit(m.Session, e.cx, "held", "held", "accepted")
	// A normal send must reach the active backend before the first turn ends.
	op := callResult[proto.OperationStatus](e.w, proto.MethodSessionSubmit, proto.SubmitParams{Session: m.Session, OperationID: "steer", RouteID: e.cx, Text: "steer"})
	require.That(t, op.State == "accepted" || op.State == "completed", op)
	e.await(t, "steer", "completed")
	e.await(t, "held", "completed")
	writeJSON(t, path, map[string]any{"completeBeforeSteerAck": true})
	e.submitCompleted(t, m.Session, e.cx, "after", "after")
	require.That(t, e.cxCount(t, "turn/start") == 3 && e.cxCount(t, "turn/steer") == 1, "native send count")
}
func TestSharedTurnSettlementRetries(t *testing.T) {
	e := queueEdgeFixture(t)
	daemon.InstallReviewFault(e.s, "root", "completed")
	daemon.InstallReviewFault(e.s, "steer", "completed")
	path := filepath.Join(e.cxHome, "fixture.json")
	writeJSON(t, path, map[string]any{"holdTurn": true, "completeBeforeSteerAck": true, "holdSteerAck": true})
	o := e.newEdgeSession(e.cx, "create")
	h := o.Session
	e.submit(h, e.cx, "root", "steer", "accepted")
	b := recoveryPeer(t, e.fixture)
	params := proto.SubmitParams{Session: h, OperationID: "steer", Text: "steer", RouteID: e.cx}
	r := b.send(proto.MethodSessionSubmit, params)
	// Wait for durable settlement of the first operation while the steer RPC
	// is still waiting for its ACK. This isn't dependent on actor scheduling.
	e.await(t, "root", "completed")
	require.NoError(t, os.WriteFile(filepath.Join(e.cxHome, "release-steer-ack"), nil, 0600))
	b.mustWait(r, nil)
	e.await(t, "steer", "completed")
	// The native history can win the race without a live steer item. Both
	// identical prompts still belong to their own receipts, in native order.
	e.w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		var ids []string
		for _, item := range s.Items {
			if item.Role == "user" {
				ids = append(ids, item.OperationID)
			}
		}
		return slices.Equal(ids, []string{"root", "steer"})
	})
	b.call(proto.MethodSessionSubmit, params, nil)
	writeJSON(t, path, map[string]any{})
	e.submitCompleted(t, h, e.cx, "after", "after")
	require.That(t, e.cxCount(t, "turn/start") == 2 && e.cxCount(t, "turn/steer") == 1, "duplicate send")
}
func TestColdHandoffTargetSubmit(t *testing.T) {
	e := queueEdgeFixture(t)
	m := reviewHandoff(t, e)
	e.stop()
	restartEdge(t, &e)
	o := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID})
	snap := e.w.snapshot(o.Session.Session)
	require.That(t, !snap.Meta.ReadOnly && snap.Meta.Phase == proto.PhaseCold && snap.Meta.BindingEpoch == 0, snap.Meta)
	e.submitCompleted(t, o.Session.Session, e.cx, "cold-next", "cold-next")
	s := e.w.until(o.Session.Session, 3*time.Second, func(s proto.Snapshot) bool {
		return slices.ContainsFunc(s.Items, func(it view.Item) bool { return it.Text == "cold-next" })
	})
	users := journeyUsers(s)
	require.That(t, len(users) == 2 && strings.HasPrefix(users[0], "# Conversation Handoff") && strings.Contains(users[0], "warm") && strings.HasSuffix(users[0], "switch") && users[1] == "cold-next", users)
	e.stop()
	// A missing destination history must not become an empty writable session.
	files := edgeFileSet(t, filepath.Join(e.cxHome, "fixture-threads"))
	require.That(t, len(files) == 1, files)
	require.NoError(t, os.Remove(files[0]))
	restartEdge(t, &e)
	waitFor(t, 5*time.Second, "reopen once discovery has seen the removal", func() bool {
		er := e.w.wait(e.w.send(proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: m.LogicalID}), &o)
		require.That(t, er == nil || (er.Code == proto.CodeUnavailable && er.Reason == "binding_changed"), er)
		return er == nil && o.Session.Availability == "missing"
	})
	require.That(t, o.Session.Phase == proto.PhaseCold && o.Session.ReadOnly, o.Session)
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionSubscribe, proto.SessionRef{Session: o.Session.Session})
	e.w.fails(proto.CodeUnavailable, proto.MethodSessionSubmit, proto.SubmitParams{Session: o.Session.Session, RouteID: e.cx, OperationID: "missing", Text: "no"})
	require.That(t, e.cxCount(t, "turn/start") == 2, "dispatched to a missing history")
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
			params := proto.SubmitParams{Session: m.Session, OperationID: "handled", RouteID: e.pi, Text: "/fixture-handled"}
			_ = e.w.wait(e.w.send(proto.MethodSessionSubmit, params), nil)
			e.await(t, "handled", "completed")
			e.w.call(proto.MethodSessionSubmit, params, nil)
			_, calls := e.piCalls(t)
			require.That(t, slices.Equal(calls, []string{"/fixture-handled"}), calls)
			for _, row := range inboxItems(e.w) {
				require.That(t, row.Kind != "unread" && row.Kind != "error", row)
			}
		})
	}
}

func TestPiStopPreconditions(t *testing.T) {
	e := queueEdgeFixture(t)
	info := e.newEdgeSession(e.pi, "source")
	e.submitCompleted(t, info.Session, e.pi, "first", "first question")
	peer := e.connect(t)
	m := peer.snapshot(info.Session).Meta
	require.That(t, m.LogicalID != "" && m.LogicalID == info.LogicalID && !m.ReadOnly, m)
	wrong := m.BindingEpoch + 1
	for _, w := range []*wire{e.w, peer} {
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
	s := e.w.snapshot(m.Session)
	require.That(t, s.Meta.Phase == proto.PhaseLive, s.Meta)
}

func TestPresentationBurstUsesCache(t *testing.T) {
	e := queueEdgeFixture(t)
	m := openEdgePi(e)
	e.submit(m.Session, e.pi, "stream", "/fixture-hold", "accepted")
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
	f, _ := recoveryDaemon(t, routeWireConfig(t, cwd, driver.Instance{ID: "local", Kind: "fake", Driver: d, Health: driver.Ready}))
	released := false
	defer func() {
		if !released {
			close(d.release)
		}
	}()
	a, b, c := recoveryPeer(t, f), recoveryPeer(t, f), recoveryPeer(t, f)
	pv := callResult[proto.ModelsPreviewResult](a, proto.MethodModelsPreview, nil)
	route := pv.Routes[0].RouteID
	o := callResult[proto.SessionOpened](a, proto.MethodSessionNew, proto.SessionNewParams{Cwd: cwd, RouteID: route})
	h := o.Session.Session
	a.snapshot(h)
	c.snapshot(h)
	entered := make(chan struct{}, 1)
	d.Plan("one", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: make(chan struct{})}})
	params := proto.SubmitParams{Session: h, RouteID: route, OperationID: "one", Text: "once"}
	ack := a.send(proto.MethodSessionSubmit, params)
	waitRouteSignal(t, entered, 3*time.Second, "no write")
	closeID := b.send(proto.MethodSessionClose, proto.SessionCloseParams{Session: h, Force: true})
	waitRouteSignal(t, d.entered, 3*time.Second, "no close")
	s := c.snapshot(h)
	require.That(t, s.Meta.SwitchState == "unknown" || s.Meta.SwitchState == "blocked", s.Meta)
	var op proto.OperationStatus
	e := a.wait(ack, &op)
	require.That(t, e == nil && op.State == "unknown", op, e)
	params.OperationID = "other"
	er := c.wait(c.send(proto.MethodSessionSubmit, params), nil)
	require.That(t, er != nil && er.Reason == "binding_closing", er)
	close(d.release)
	released = true
	e = b.wait(closeID, nil)
	require.That(t, e != nil && e.Reason == "cleanup_pending", e)
	e = c.wait(c.send(proto.MethodSessionSubmit, params), nil)
	require.That(t, e != nil && e.Reason == "binding_closing", e)
	b.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h, Force: true}, nil)
	if d.Counts().NativeSends != 1 {
		t.Fatal(d.Counts())
	}
}
