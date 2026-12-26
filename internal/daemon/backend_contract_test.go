package daemon_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

// minimalBinding implements strictly driver.Binding (no LiveCatalog,
// IdleChecker, WriteBarrier, LiveHistoryReader, Responder, Forker, Compactor,
// or CommandSource).
type minimalBinding struct{ b driver.Binding }

func (m minimalBinding) Source() driver.Source { return m.b.Source() }
func (m minimalBinding) Send(ctx context.Context, in driver.Input) (driver.Receipt, error) {
	return m.b.Send(ctx, in)
}
func (m minimalBinding) Stop(ctx context.Context) error { return m.b.Stop(ctx) }
func (m minimalBinding) Events() <-chan driver.Event    { return m.b.Events() }
func (m minimalBinding) Close() error                   { return m.b.Close() }

type liveCatalogBinding struct {
	minimalBinding
	live func(context.Context, *driver.ModelList) ([]driver.RouteModel, error)
}

func (b liveCatalogBinding) LiveModels(ctx context.Context, list *driver.ModelList) ([]driver.RouteModel, error) {
	return b.live(ctx, list)
}

type idleCheckingBinding struct {
	minimalBinding
	idle func(context.Context) (bool, error)
}

func (b idleCheckingBinding) ConfirmIdle(ctx context.Context) (bool, error) {
	return b.idle(ctx)
}

// minimalDriver implements strictly driver.Driver (no optional Driver
// interfaces). Tests configure hooks to observe OpenRequest and choose which
// optional Binding capabilities (if any) are exposed.
type minimalDriver struct {
	fake *drivertest.Fake
	wrap func(driver.Binding) driver.Binding

	mu         sync.Mutex
	nsOverride *string
	requests   []driver.OpenRequest
	bindings   []driver.Binding
}

func (d *minimalDriver) setNamespace(ns string) {
	d.mu.Lock()
	d.nsOverride = &ns
	d.mu.Unlock()
}

func (d *minimalDriver) Namespace() string {
	d.mu.Lock()
	override := d.nsOverride
	d.mu.Unlock()
	if override != nil {
		return *override
	}
	return d.fake.Namespace()
}

func (d *minimalDriver) ReadHistory(ctx context.Context, key driver.NativeKey, span driver.Span) (driver.History, error) {
	return d.fake.ReadHistory(ctx, key, span)
}

func (d *minimalDriver) Models(ctx context.Context, cwd string) ([]driver.RouteModel, error) {
	return d.fake.Models(ctx, cwd)
}

func (d *minimalDriver) Discover(ctx context.Context, cursor string) (driver.Page, error) {
	return d.fake.Discover(ctx, cursor)
}

func (d *minimalDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	d.mu.Lock()
	d.requests = append(d.requests, req)
	d.mu.Unlock()
	b, err := d.fake.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.bindings = append(d.bindings, b)
	d.mu.Unlock()
	if d.wrap != nil {
		return d.wrap(b), nil
	}
	return minimalBinding{b: b}, nil
}

func (d *minimalDriver) lastRequest() driver.OpenRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.requests[len(d.requests)-1]
}

func (d *minimalDriver) lastBinding() driver.Binding {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.bindings[len(d.bindings)-1]
}

func contractModels() []driver.RouteModel {
	return []driver.RouteModel{
		{
			Model:      driver.Model{Provider: "p", ID: "m1", Name: "Model One"},
			Thinking:   []string{"low", "high"},
			Images:     false,
			SpeedTiers: map[string]string{"normal": "standard", "fast": "priority"},
		},
		{
			Model:    driver.Model{Provider: "p", ID: "m2", Name: "Model Two"},
			Thinking: []string{"medium"},
			Images:   true,
		},
	}
}

func startContractDaemon(t *testing.T, caps driver.Capabilities, drv driver.Driver) (fixture, *wire, string) {
	t.Helper()
	cwd := t.TempDir()
	reg, err := driver.NewRegistry(driver.Instance{
		ID:           "minimal",
		Kind:         "fake",
		Capabilities: caps,
		Driver:       drv,
		Health:       driver.Ready,
	})
	require.NoError(t, err)
	f, _ := recoveryDaemon(t, daemon.Config{
		Token:       "secret",
		Cwd:         cwd,
		StateDir:    filepath.Join(cwd, "state"),
		Backends:    reg,
		NoPlanUsage: true,
	})
	return f, recoveryPeer(t, f), cwd
}

func findRouteByModel(t *testing.T, rows []proto.ModelRoute, model string) proto.ModelRoute {
	t.Helper()
	for _, r := range rows {
		if r.Model == model {
			return r
		}
	}
	t.Fatalf("model %q not found in %+v", model, rows)
	return proto.ModelRoute{}
}

func TestBackendContractRegistrationAndNamespace(t *testing.T) {
	t.Parallel()
	t.Run("empty-namespace-rejected", func(t *testing.T) {
		empty := ""
		fk := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "real", RouteModels: contractModels()})
		drv := &minimalDriver{fake: fk, nsOverride: &empty}
		_, w, cwd := startContractDaemon(t, driver.Capabilities{}, drv)

		// Empty namespace must not publish selectable routes.
		pvErr := w.wait(w.send(proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd}), nil)
		require.That(t, pvErr != nil, "empty namespace published routes")

		// Even if a route was previewed before the namespace became empty,
		// session.new must reject creation with unverified_identity.
		drv.setNamespace("real")
		pv := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
		require.That(t, len(pv.Routes) == 2 && pv.Routes[0].RouteID != "", pv)
		drv.setNamespace("")

		err := w.wait(w.send(proto.MethodSessionNew, proto.SessionNewParams{
			Cwd:        cwd,
			CreationID: "empty-ns",
			RouteID:    pv.Routes[0].RouteID,
		}), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && (err.Reason == "model_catalog_unavailable" || err.Reason == "unverified_identity"), err)
		require.That(t, fk.Counts().Created == 0 && fk.Counts().Opened == 0, fk.Counts())

		reg, regErr := driver.NewRegistry(driver.Instance{ID: "minimal", Kind: "fake", Driver: drv, Health: driver.Ready})
		require.NoError(t, regErr)
		var ctrl execution.Controller
		_, openErr := ctrl.Open(t.Context(), reg, "minimal", driver.OpenRequest{CWD: cwd, Epoch: 1})
		require.That(t, errors.Is(openErr, execution.ErrIdentity) && fk.Counts().Created == 0, openErr, fk.Counts())
	})

	t.Run("mismatched-open-namespace-rejected", func(t *testing.T) {
		declared := "declared-ns"
		fk := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "actual-ns", RouteModels: contractModels()})
		drv := &minimalDriver{fake: fk, nsOverride: &declared}
		reg, err := driver.NewRegistry(driver.Instance{ID: "minimal", Kind: "fake", Driver: drv, Health: driver.Ready})
		require.NoError(t, err)
		var ctrl execution.Controller
		_, openErr := ctrl.Open(t.Context(), reg, "minimal", driver.OpenRequest{CWD: t.TempDir(), Epoch: 1})
		require.That(t, errors.Is(openErr, execution.ErrIdentity) && fk.Counts().Writers == 0, openErr, fk.Counts())
	})
}

func TestBackendContractColdAndLiveCatalog(t *testing.T) {
	t.Parallel()
	t.Run("minimal-without-live-catalog-uses-cold-models", func(t *testing.T) {
		fk := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "ns-cold", RouteModels: contractModels()})
		drv := &minimalDriver{fake: fk}
		_, w, cwd := startContractDaemon(t, driver.Capabilities{SetThinking: true, Images: true}, drv)

		pv := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
		r1 := findRouteByModel(t, pv.Routes, "m1")
		require.That(t, pv.Routes[0].RouteID == r1.RouteID && r1.Available && slices.Equal(r1.Thinking, []string{"low", "high"}) && slices.Equal(r1.Speeds, []string{"normal", "fast"}), pv)

		opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
			Cwd:        cwd,
			CreationID: "c1",
			RouteID:    r1.RouteID,
			Thinking:   "low",
		})
		h := opened.Session.Session
		w.snapshot(h)

		// session.models succeeds using cold Driver.Models when LiveCatalog is omitted.
		live := callResult[proto.ModelsResult](w, proto.MethodSessionModels, proto.SessionRef{Session: h})
		require.That(t, len(live.Routes) == 2 && findRouteByModel(t, live.Routes, "m1").RouteID == r1.RouteID, live)

		op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
			Session:     h,
			RouteID:     r1.RouteID,
			OperationID: "op-cold",
			Intent:      "next",
			Text:        "hello minimal",
			Thinking:    "low",
			Speed:       "fast",
		})
		require.That(t, op.State == "accepted", op)
		require.NoError(t, fk.Emit(drv.lastBinding(), driver.Event{Kind: driver.TurnEnded, TurnID: op.NativeReceipt, Outcome: driver.TurnCompleted}))
		w.waitCompleted(t, &op, "op-cold", 3*time.Second, "minimal op completed")
		require.That(t, fk.Counts().NativeSends == 1, fk.Counts())
	})

	t.Run("live-catalog-failure-never-falls-back-to-cold", func(t *testing.T) {
		fk := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "ns-live-fail", RouteModels: contractModels()})
		liveErr := errors.New("live probe offline")
		var liveCalls atomic.Int32
		drv := &minimalDriver{
			fake: fk,
			wrap: func(b driver.Binding) driver.Binding {
				return liveCatalogBinding{
					minimalBinding: minimalBinding{b: b},
					live: func(context.Context, *driver.ModelList) ([]driver.RouteModel, error) {
						liveCalls.Add(1)
						return nil, liveErr
					},
				}
			},
		}
		_, w, cwd := startContractDaemon(t, driver.Capabilities{SetThinking: true}, drv)
		pv := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
		r1 := findRouteByModel(t, pv.Routes, "m1")

		opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
			Cwd:        cwd,
			CreationID: "c-live-fail",
			RouteID:    r1.RouteID,
		})
		h := opened.Session.Session
		w.snapshot(h)

		err := w.wait(w.send(proto.MethodSessionModels, proto.SessionRef{Session: h}), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "model_catalog_unavailable", err)

		submitErr := w.wait(w.send(proto.MethodSessionSubmit, proto.SubmitParams{
			Session:     h,
			RouteID:     r1.RouteID,
			OperationID: "op-blocked",
			Intent:      "next",
			Text:        "must not send",
		}), nil)
		require.That(t, submitErr != nil && submitErr.Code == proto.CodeUnavailable && submitErr.Reason == "model_catalog_unavailable", submitErr)
		require.That(t, liveCalls.Load() >= 2 && fk.Counts().NativeSends == 0, liveCalls.Load(), fk.Counts())
	})

	t.Run("live-catalog-narrowing-rejects-cold-only-route", func(t *testing.T) {
		fk := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "ns-live-narrow", RouteModels: contractModels()})
		onlyM1 := contractModels()[:1]
		drv := &minimalDriver{
			fake: fk,
			wrap: func(b driver.Binding) driver.Binding {
				return liveCatalogBinding{
					minimalBinding: minimalBinding{b: b},
					live: func(context.Context, *driver.ModelList) ([]driver.RouteModel, error) {
						return onlyM1, nil
					},
				}
			},
		}
		_, w, cwd := startContractDaemon(t, driver.Capabilities{SetThinking: true, Images: true}, drv)
		pv := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
		r1 := findRouteByModel(t, pv.Routes, "m1")
		r2 := findRouteByModel(t, pv.Routes, "m2")

		opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
			Cwd:        cwd,
			CreationID: "c-narrow",
			RouteID:    r1.RouteID,
		})
		h := opened.Session.Session
		w.snapshot(h)

		err := w.wait(w.send(proto.MethodSessionSubmit, proto.SubmitParams{
			Session:     h,
			RouteID:     r2.RouteID,
			OperationID: "op-narrow-reject",
			Intent:      "next",
			Text:        "disallowed by live catalog",
		}), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "route_unavailable", err)
		require.That(t, fk.Counts().NativeSends == 0, fk.Counts())
	})
}

func TestBackendContractCreateAndSequentialModelParams(t *testing.T) {
	t.Parallel()
	fk := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "ns-params", RouteModels: contractModels()})
	drv := &minimalDriver{fake: fk}
	_, w, cwd := startContractDaemon(t, driver.Capabilities{SetThinking: true, Images: true}, drv)

	pv := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
	r1 := findRouteByModel(t, pv.Routes, "m1")
	r2 := findRouteByModel(t, pv.Routes, "m2")

	// Creation passes InitialModel and InitialThinking from the route request
	// without attaching file-store CreatePath/RecordLease/CheckDiscard hooks.
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
		Cwd:        cwd,
		CreationID: "c-init",
		RouteID:    r1.RouteID,
		Thinking:   "high",
	})
	req := drv.lastRequest()
	require.That(t, req.InitialModel == (driver.Model{Provider: "p", ID: "m1"}) && req.InitialThinking == "high", req)
	require.That(t, req.CreatePath == "" && req.RecordLease == nil && req.CheckDiscard == nil, req)

	h := opened.Session.Session
	w.snapshot(h)

	// First send on model m1 (thinking=low, speed=fast).
	op1 := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
		Session:     h,
		RouteID:     r1.RouteID,
		OperationID: "seq-1",
		Intent:      "next",
		Text:        "first",
		Thinking:    "low",
		Speed:       "fast",
	})
	require.That(t, op1.State == "accepted", op1)
	require.NoError(t, fk.Emit(drv.lastBinding(), driver.Event{Kind: driver.TurnEnded, TurnID: op1.NativeReceipt, Outcome: driver.TurnCompleted}))
	w.waitCompleted(t, &op1, "seq-1", 3*time.Second, "seq-1 completed")

	// Reject unsupported thinking, speed, and images with zero extra native sends.
	badThinking := w.wait(w.send(proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, RouteID: r1.RouteID, OperationID: "bad-think", Intent: "next", Text: "x", Thinking: "medium",
	}), nil)
	require.That(t, badThinking != nil && badThinking.Reason == "unsupported_thinking", badThinking)

	badSpeed := w.wait(w.send(proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, RouteID: r2.RouteID, OperationID: "bad-speed", Intent: "next", Text: "x", Speed: "fast",
	}), nil)
	require.That(t, badSpeed != nil && badSpeed.Code == proto.CodeBadRequest, badSpeed)

	badImg := w.wait(w.send(proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, RouteID: r1.RouteID, OperationID: "bad-img", Intent: "next", Text: "x",
		Images: []view.Image{{MimeType: "image/png", Data: "AQID"}},
	}), nil)
	require.That(t, badImg != nil && badImg.Reason == "unsupported_images", badImg)
	require.That(t, fk.Counts().NativeSends == 1, fk.Counts())

	// Second send switches to model m2 (thinking=medium, with image).
	op2 := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
		Session:     h,
		RouteID:     r2.RouteID,
		OperationID: "seq-2",
		Intent:      "next",
		Text:        "second",
		Thinking:    "medium",
		Images:      []view.Image{{MimeType: "image/png", Data: "AQID"}},
	})
	require.That(t, op2.State == "accepted", op2)
	require.NoError(t, fk.Emit(drv.lastBinding(), driver.Event{Kind: driver.TurnEnded, TurnID: op2.NativeReceipt, Outcome: driver.TurnCompleted}))
	w.waitCompleted(t, &op2, "seq-2", 3*time.Second, "seq-2 completed")

	dispatches := fk.Dispatches()
	require.That(t, len(dispatches) == 2, dispatches)
	require.That(t, dispatches[0].Model == "m1" && dispatches[0].Provider == "p" && dispatches[0].Thinking == "low" && dispatches[0].Speed == "fast" && len(dispatches[0].Images) == 0, dispatches[0])
	require.That(t, dispatches[1].Model == "m2" && dispatches[1].Provider == "p" && dispatches[1].Thinking == "medium" && dispatches[1].Speed == "" && len(dispatches[1].Images) == 1, dispatches[1])
}

func TestBackendContractTurnOutcomesAndQueueProtection(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		outcome    driver.TurnOutcome
		text       string
		wantState  string
		wantReason string
		wantPaused bool
		resumable  bool
	}{
		{name: "completed-with-text", outcome: driver.TurnCompleted, text: "diagnostic note", wantState: "completed", wantReason: "", wantPaused: false},
		{name: "failed-empty-text", outcome: driver.TurnFailed, text: "", wantState: "failed", wantReason: "turn_failed", wantPaused: true, resumable: true},
		{name: "interrupted-empty-text", outcome: driver.TurnInterrupted, text: "", wantState: "failed", wantReason: "interrupted", wantPaused: true, resumable: true},
		{name: "no-evidence", outcome: driver.NoTurnEvidence, text: "", wantState: "accepted", wantReason: "terminal_unknown", wantPaused: true, resumable: false},
		{name: "in-progress-not-terminal", outcome: driver.TurnInProgress, text: "", wantState: "accepted", wantReason: "terminal_unknown", wantPaused: true, resumable: false},
	}

	for _, timing := range []string{"normal", "early-before-ack"} {
		for _, tc := range cases {
			t.Run(timing+"/"+tc.name, func(t *testing.T) {
				fk := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "ns-outcome", RouteModels: contractModels()})
				drv := &minimalDriver{fake: fk}
				f, w, cwd := startContractDaemon(t, driver.Capabilities{SetThinking: true}, drv)
				observer := recoveryPeer(t, f)

				pv := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
				route := findRouteByModel(t, pv.Routes, "m1").RouteID
				opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
					Cwd: cwd, CreationID: "c", RouteID: route,
				})
				h := opened.Session.Session
				w.snapshot(h)
				observer.snapshot(h)

				var op1 proto.OperationStatus
				if timing == "early-before-ack" {
					gate := make(chan struct{})
					entered := make(chan struct{}, 1)
					fk.Plan("op-1", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: gate}})
					reqID := w.send(proto.MethodSessionSubmit, proto.SubmitParams{
						Session: h, RouteID: route, OperationID: "op-1", Intent: "next", Text: "first",
					})
					select {
					case <-entered:
					case <-time.After(3 * time.Second):
						t.Fatal("op-1 not accepted")
					}
					// Use a dialog event as an observable FIFO barrier ensuring TurnEnded
					// is processed by the actor before releasing the Send ACK.
					for _, ev := range []driver.Event{
						{Kind: driver.TurnEnded, TurnID: "turn-1", Outcome: tc.outcome, Text: tc.text},
						{Kind: driver.ApprovalRequested, TurnID: "turn-1", Dialog: &driver.Dialog{ID: "barrier", Method: "confirm", Title: "barrier"}},
					} {
						require.NoError(t, fk.Emit(drv.lastBinding(), ev))
					}
					observer.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 })
					close(gate)
					err := w.wait(reqID, &op1)
					require.That(t, err == nil, err)
				} else {
					op1 = callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
						Session: h, RouteID: route, OperationID: "op-1", Intent: "next", Text: "first",
					})
					require.That(t, op1.State == "accepted", op1)
					// Queue a follower while op-1 is active to verify error/unknown
					// outcomes never dispatch subsequent queued messages.
					op2 := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
						Session: h, RouteID: route, OperationID: "op-2", Intent: "next", Text: "queued",
					})
					require.That(t, op2.State == "queued", op2)
					require.NoError(t, fk.Emit(drv.lastBinding(), driver.Event{
						Kind: driver.TurnEnded, TurnID: op1.NativeReceipt, Outcome: tc.outcome, Text: tc.text,
					}))
				}

				waitFor(t, 3*time.Second, "op-1 settlement", func() bool {
					got := callResult[proto.OperationStatus](observer, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-1"})
					return got.State == tc.wantState && got.Reason == tc.wantReason
				})

				if timing == "normal" && tc.outcome == driver.TurnCompleted {
					waitFor(t, 3*time.Second, "op-2 auto-dispatched", func() bool {
						return callResult[proto.OperationStatus](observer, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-2"}).State == "accepted"
					})
					require.That(t, !observer.snapshot(h).Meta.QueuePaused && fk.Counts().NativeSends == 2, fk.Counts())
					return
				}

				meta := observer.until(h, 3*time.Second, func(s proto.Snapshot) bool {
					return !s.Meta.Busy && s.Meta.QueuePaused == tc.wantPaused
				}).Meta
				require.That(t, meta.QueuePaused == tc.wantPaused, meta)

				if timing != "normal" {
					require.That(t, fk.Counts().NativeSends == 1, fk.Counts())
					return
				}

				// Non-completed outcome must hold op-2 queued and never auto-dispatch.
				require.That(t, callResult[proto.OperationStatus](observer, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-2"}).State == "queued", "op-2 escaped pause")
				require.That(t, fk.Counts().NativeSends == 1, fk.Counts())

				if tc.resumable {
					w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: h}, nil)
					waitFor(t, 3*time.Second, "op-2 resumed", func() bool {
						return callResult[proto.OperationStatus](observer, proto.MethodOperationsGet, proto.OperationRef{OperationID: "op-2"}).State == "accepted"
					})
					require.That(t, fk.Counts().NativeSends == 2, fk.Counts())
				} else {
					resumeErr := w.wait(w.send(proto.MethodSessionResumePending, proto.SessionRef{Session: h}), nil)
					require.That(t, resumeErr != nil && resumeErr.Code == proto.CodeUnavailable && resumeErr.Reason == "reconciliation_required", resumeErr)
					require.That(t, fk.Counts().NativeSends == 1, fk.Counts())
				}
			})
		}
	}
}

func TestBackendContractCloseReopenAndCapabilityRejection(t *testing.T) {
	t.Parallel()
	t.Run("minimal-backend-rejects-unsupported-capabilities-and-reopens-cold", func(t *testing.T) {
		cwd := t.TempDir()
		fk := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "ns-caps", RouteModels: contractModels()})
		// Seed a cold native session before starting the daemon so the initial
		// scanner pass indexes it deterministically without waiting 60s.
		key := fk.Seed("seed-1", cwd, "m1", []driver.Record{{ID: "m1", Role: "user", Text: "cold seed"}})
		drv := &minimalDriver{fake: fk}
		reg, err := driver.NewRegistry(driver.Instance{
			ID:     "minimal",
			Kind:   "fake",
			Driver: drv,
			Health: driver.Ready,
		})
		require.NoError(t, err)
		f, _ := recoveryDaemon(t, daemon.Config{
			Token:       "secret",
			Cwd:         cwd,
			StateDir:    filepath.Join(cwd, "state"),
			Backends:    reg,
			NoPlanUsage: true,
		})
		w := recoveryPeer(t, f)
		pv := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
		route := findRouteByModel(t, pv.Routes, "m1").RouteID

		// Wait for scanner to index seed-1, then cold-open without starting a writer.
		var logicalID string
		waitFor(t, 3*time.Second, "seed indexed", func() bool {
			list := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Indexed: true})
			for _, s := range list.Sessions {
				if s.NativeID == key.ID {
					logicalID = s.LogicalID
					return true
				}
			}
			return false
		})
		cold := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
		h := cold.Session.Session
		snap := w.snapshot(h)
		require.That(t, snap.Meta.Phase == proto.PhaseCold && fk.Counts().Opened == 0 && len(snap.Items) == 1 && snap.Items[0].Text == "cold seed", snap, fk.Counts())

		// First submit opens writer epoch 1.
		op1 := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
			Session: h, RouteID: route, OperationID: "op-1", Intent: "next", Text: "wake writer",
		})
		require.That(t, op1.State == "accepted", op1)
		epoch1 := w.snapshot(h).Meta.BindingEpoch
		require.That(t, epoch1 > 0 && fk.Counts().Opened == 1, epoch1, fk.Counts())

		// Unsupported steer while turn is active -> explicit rejection, 0 extra sends.
		steerErr := w.wait(w.send(proto.MethodSessionSubmit, proto.SubmitParams{
			Session: h, RouteID: route, OperationID: "steer-bad", Intent: "steer", Text: "no steer",
		}), nil)
		require.That(t, steerErr != nil && steerErr.Code == proto.CodeUnavailable && steerErr.Reason == "unsupported_intent", steerErr)
		require.That(t, fk.Counts().NativeSends == 1, fk.Counts())

		// Complete op-1.
		require.NoError(t, fk.Emit(drv.lastBinding(), driver.Event{Kind: driver.TurnEnded, TurnID: op1.NativeReceipt, Outcome: driver.TurnCompleted}))
		w.waitCompleted(t, &op1, "op-1", 3*time.Second, "op-1 completed")

		// Unsupported optional capabilities are explicitly rejected (never downgraded).
		cmdErr := w.wait(w.send(proto.MethodSessionCommands, proto.SessionRef{Session: h}), nil)
		require.That(t, cmdErr != nil && cmdErr.Code == proto.CodeUnavailable, cmdErr)

		compactErr := w.wait(w.send(proto.MethodSessionCompact, proto.CompactParams{Session: h}), nil)
		require.That(t, compactErr != nil && compactErr.Code == proto.CodeUnavailable, compactErr)

		forkErr := w.wait(w.send(proto.MethodSessionFork, proto.SessionForkParams{Session: h, Entry: snap.Items[0].ID}), nil)
		require.That(t, forkErr != nil && forkErr.Code == proto.CodeUnavailable, forkErr)

		// Without IdleChecker, non-force close must refuse with CodeBusy (never force-close silently).
		closeErr := w.wait(w.send(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}), nil)
		require.That(t, closeErr != nil && closeErr.Code == proto.CodeBusy && fk.Counts().Writers == 1, closeErr, fk.Counts())

		// Explicit force close releases the writer and transitions back to PhaseCold.
		w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h, Force: true}, nil)
		w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })
		require.That(t, fk.Counts().Writers == 0, fk.Counts())

		// Re-submitting on the same cold handle opens a new generation with higher epoch.
		op2 := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
			Session: h, RouteID: route, OperationID: "op-2", Intent: "next", Text: "second open",
		})
		require.That(t, op2.State == "accepted", op2)
		epoch2 := w.snapshot(h).Meta.BindingEpoch
		require.That(t, epoch2 > epoch1 && fk.Counts().Opened == 2, epoch1, epoch2, fk.Counts())
		require.NoError(t, fk.Emit(drv.lastBinding(), driver.Event{Kind: driver.TurnEnded, TurnID: op2.NativeReceipt, Outcome: driver.TurnCompleted}))
		w.waitCompleted(t, &op2, "op-2", 3*time.Second, "op-2 completed")

		// Close and unsubscribe, then cold-open from another peer without starting a writer.
		w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h, Force: true}, nil)
		w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })
		w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: h}, nil)
		peer2 := recoveryPeer(t, f)
		reopened := callResult[proto.SessionOpened](peer2, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
		h2 := reopened.Session.Session
		snap2 := peer2.snapshot(h2)
		require.That(t, snap2.Meta.Phase == proto.PhaseCold && fk.Counts().Opened == 2 && fk.Counts().Writers == 0, snap2.Meta, fk.Counts())

		op3 := callResult[proto.OperationStatus](peer2, proto.MethodSessionSubmit, proto.SubmitParams{
			Session: h2, RouteID: route, OperationID: "op-3", Intent: "next", Text: "reopened open",
		})
		require.That(t, op3.State == "accepted" && fk.Counts().Opened == 3, op3, fk.Counts())
		require.NoError(t, fk.Emit(drv.lastBinding(), driver.Event{Kind: driver.TurnEnded, TurnID: op3.NativeReceipt, Outcome: driver.TurnCompleted}))
		peer2.waitCompleted(t, &op3, "op-3", 3*time.Second, "op-3 completed")
	})

	t.Run("idle-checker-authorizes-graceful-close", func(t *testing.T) {
		fk := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "ns-idle", RouteModels: contractModels()})
		drv := &minimalDriver{
			fake: fk,
			wrap: func(b driver.Binding) driver.Binding {
				return idleCheckingBinding{
					minimalBinding: minimalBinding{b: b},
					idle:           func(context.Context) (bool, error) { return true, nil },
				}
			},
		}
		_, w, cwd := startContractDaemon(t, driver.Capabilities{}, drv)
		pv := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
		route := findRouteByModel(t, pv.Routes, "m1").RouteID
		opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
			Cwd: cwd, CreationID: "c-idle", RouteID: route,
		})
		h := opened.Session.Session
		w.snapshot(h)
		w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}, nil)
		w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })
		require.That(t, fk.Counts().Writers == 0, fk.Counts())
	})

	t.Run("queue-pumps-without-idle-checker-after-dialog", func(t *testing.T) {
		fk := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "ns-no-idle", RouteModels: contractModels()})
		drv := &minimalDriver{fake: fk}
		_, w, cwd := startContractDaemon(t, driver.Capabilities{}, drv)
		pv := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
		route := findRouteByModel(t, pv.Routes, "m1").RouteID
		opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
			Cwd: cwd, CreationID: "c-no-idle", RouteID: route,
		})
		h := opened.Session.Session
		w.snapshot(h)

		// An active dialog makes h.busy() true without an active turn; queuing a
		// next input and ending the dialog exercises reconcileLifecycle() on a
		// binding without IdleChecker, which must pump rather than wedge.
		dlg := &driver.Dialog{ID: "d1", Method: "confirm", Title: "Wait"}
		require.NoError(t, fk.Emit(drv.lastBinding(), driver.Event{Kind: driver.ApprovalRequested, TurnID: "ext-1", Dialog: dlg}))
		w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 1 && s.Meta.Status == proto.StatusWaiting })

		queued := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
			Session: h, RouteID: route, OperationID: "after-dialog", Intent: "next", Text: "dispatch me",
		})
		require.That(t, queued.State == "queued" && fk.Counts().NativeSends == 0, queued, fk.Counts())

		require.NoError(t, fk.Emit(drv.lastBinding(), driver.Event{Kind: driver.ApprovalEnded, TurnID: "ext-1", Dialog: dlg}))
		waitFor(t, 3*time.Second, "queued input dispatched without IdleChecker", func() bool {
			return callResult[proto.OperationStatus](w, proto.MethodOperationsGet, proto.OperationRef{OperationID: "after-dialog"}).State == "accepted"
		})
		require.That(t, fk.Counts().NativeSends == 1, fk.Counts())
	})

	t.Run("keyed-minimal-backend-missing-turn-id-fences-unknown", func(t *testing.T) {
		fk := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "ns-no-turnid", RouteModels: contractModels()})
		drv := &minimalDriver{
			fake: fk,
			wrap: func(b driver.Binding) driver.Binding {
				return emptyTurnReceiptBinding{minimalBinding: minimalBinding{b: b}}
			},
		}
		_, w, cwd := startContractDaemon(t, driver.Capabilities{}, drv)
		pv := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: cwd})
		route := findRouteByModel(t, pv.Routes, "m1").RouteID
		opened := callResult[proto.SessionOpened](w, proto.MethodSessionNew, proto.SessionNewParams{
			Cwd: cwd, CreationID: "c-no-turnid", RouteID: route,
		})
		h := opened.Session.Session
		w.snapshot(h)

		op := callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, proto.SubmitParams{
			Session: h, RouteID: route, OperationID: "missing-turn", Intent: "next", Text: "hello",
		})
		require.That(t, op.State == "unknown", op)
		require.That(t, w.snapshot(h).Meta.QueuePaused, "queue not paused on missing TurnID")

		// Subsequent submit is fenced with reconciliation_required rather than wedged.
		err := w.wait(w.send(proto.MethodSessionSubmit, proto.SubmitParams{
			Session: h, RouteID: route, OperationID: "after-missing-turn", Intent: "next", Text: "blocked",
		}), nil)
		require.That(t, err != nil && err.Code == proto.CodeUnavailable && err.Reason == "reconciliation_required", err)
		require.That(t, fk.Counts().NativeSends == 1, fk.Counts())
	})
}

type emptyTurnReceiptBinding struct{ minimalBinding }

func (b emptyTurnReceiptBinding) Send(ctx context.Context, in driver.Input) (driver.Receipt, error) {
	r, err := b.minimalBinding.Send(ctx, in)
	r.TurnID = ""
	return r, err
}
