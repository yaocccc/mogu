//go:build linux

package daemon

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type controlDriver struct {
	*drivertest.Fake
	mu                sync.Mutex
	initialState      *driver.StateUpdate
	admitted, release chan struct{}
	admittedOnce      sync.Once
	releaseOnce       sync.Once
	compactErr        error
	stopErr           error
	openCalls         atomic.Int32
	compactCalls      atomic.Int32
	commandsCalls     atomic.Int32
	stopCalls         atomic.Int32
}

type controlBinding struct {
	driver.Binding
	d       *controlDriver
	initial *driver.StateUpdate
	closed  atomic.Bool
}

func (b *controlBinding) InitialState() *driver.StateUpdate { return b.initial }

func (d *controlDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	d.openCalls.Add(1)
	d.mu.Lock()
	initial := d.initialState
	d.mu.Unlock()
	b, err := d.Fake.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	return &controlBinding{Binding: b, d: d, initial: initial}, nil
}

func (d *controlDriver) markAdmitted() {
	d.mu.Lock()
	ch := d.admitted
	d.mu.Unlock()
	if ch != nil {
		d.admittedOnce.Do(func() { close(ch) })
	}
}

func (d *controlDriver) releaseCompact() {
	d.mu.Lock()
	ch := d.release
	d.mu.Unlock()
	if ch != nil {
		d.releaseOnce.Do(func() { close(ch) })
	}
}

func (b *controlBinding) CompactWritten(ctx context.Context, _ string, written chan<- struct{}) error {
	b.d.compactCalls.Add(1)
	if written != nil {
		close(written)
	}
	b.d.mu.Lock()
	release, compactErr := b.d.release, b.d.compactErr
	b.d.mu.Unlock()
	b.d.markAdmitted()
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if b.closed.Load() {
		return driver.ErrClosed
	}
	return compactErr
}

func (b *controlBinding) Stop(ctx context.Context) error {
	b.d.stopCalls.Add(1)
	if b.d.stopErr != nil {
		return b.d.stopErr
	}
	b.d.releaseCompact()
	return b.Binding.Stop(ctx)
}

func (b *controlBinding) Commands(context.Context) ([]driver.Command, error) {
	b.d.commandsCalls.Add(1)
	return []driver.Command{{Name: "cmd", Source: "extension"}}, nil
}

func (b *controlBinding) Close() error {
	b.closed.Store(true)
	b.d.releaseCompact()
	return b.Binding.Close()
}

func configureControlCapabilities(t *testing.T, h *handle, caps driver.Capabilities) {
	t.Helper()
	h.file = ""
	owner, err := h.s.backends.Writer(h.source)
	require.NoError(t, err)
	owner.Capabilities = caps
	h.s.backends, err = driver.NewRegistry(owner)
	require.NoError(t, err)
	h.routes.presentation = presentationCache{
		key: presentationKey{id: h.logicalID, cwd: h.state.Cwd, epoch: h.routes.epoch},
	}
	h.routes.presentation.record(true, false, true)
}

func drainControlIdle(t *testing.T, h *handle) {
	t.Helper()
	for h.routes.control.phase != controlIdle || h.routes.stopping {
		nextCodexPost(t, h)()
	}
}

func stopActor(t *testing.T, stopErr error, debt bool) (*exitFixture, *controlDriver) {
	t.Helper()
	d := &controlDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi"}), stopErr: stopErr}
	f := newCatalogActor(t, d)
	h := f.h
	op, _, err := h.s.index.RegisterOperation(t.Context(), catalog.Operation{ID: "parent", LogicalID: h.logicalID, Route: "route", Intent: "next"}, []byte("once"))
	require.NoError(t, err)
	op, err = h.s.index.AdvanceOperation(t.Context(), op.ID, op.State, "send_attempting", "", "")
	require.NoError(t, err)
	if debt {
		InstallReviewFault(h.s, op.ID, "accepted")
	}
	h.routes.sending = &routeInput{op: op, member: h.nativeRef}
	h.finishRoute(h.routes.sending, driver.Receipt{State: driver.Accepted, Disposition: driver.Started, TurnID: "turn"}, "")
	require.That(t, h.routes.hasDebt() == debt)
	return f, d
}

func TestConcurrentReportDiscovery(t *testing.T) {
	for _, fail := range []bool{false, true} {
		f := newAdmissionFixture(t)
		h := f.h
		if fail {
			f.d.liveErr = driver.ErrUnavailable
		}
		p := h.s.localPeer(t.Context(), h.logicalID)
		v := f.input("first")
		h.routeRequest(p, sessionCall{Frame: proto.Frame{Method: proto.MethodSessionSubmit}, submit: &v, wakeAfter: time.Now().UnixNano()})
		nextCodexPost(t, h)() // initial ledger read
		lookup := nextCodexPost(t, h)
		// The directory result hasn't reached the actor. An explicit
		// report must fail fast; an automatic one must not start a probe.
		ready := checkReportContention(t, h)
		lookup()
		for len(p.local) == 0 {
			nextCodexPost(t, h)()
		}
		result, err := p.awaitLocal()
		if fail {
			require.That(t, routeReason(err, "") == "model_catalog_unavailable" && f.d.Counts().NativeSends == 0, err)
		} else {
			require.NoError(t, err)
			require.That(t, result.(acceptedReport).State == "accepted", result)
			require.That(t, h.routes.wakeReady == ready && f.d.models.Load() == 2, "want one lookup and one preflight")
			f.settle("first")
		}
		select {
		case <-ready:
		default:
			t.Fatal("report still waiting after lookup failure or settlement")
		}
	}
}

func TestExplicitReportAwaitingAcceptance(t *testing.T) {
	f, _ := stopActor(t, nil, true)
	f.h.routes.wakeOperation = "parent"
	checkReportContention(t, f.h)
}

func TestExplicitReportDuringSteerDebt(t *testing.T) {
	f := newAdmissionFixture(t)
	f.finish(f.start(f.p1, f.input("root")), "accepted")
	h := f.h
	InstallReviewFault(h.s, "report", "accepted")
	p := h.s.localPeer(t.Context(), h.logicalID)
	p.explicitReport = true
	v := f.input("report")
	h.routeRequest(p, sessionCall{Frame: proto.Frame{Method: proto.MethodSessionSubmit}, submit: &v, wakeAfter: time.Now().UnixNano()})
	for len(p.local) == 0 {
		nextCodexPost(t, h)()
	}
	result, err := p.awaitLocal()
	_, accepted := result.(acceptedReport)
	r := &h.routes
	require.That(t, accepted && err != nil && r.sending == nil && r.acceptedDebt != nil && r.acceptedDebt.op.Intent == "steer", result, err)
	require.That(t, r.runningInput() == "root" && r.wakeOperation == "", r.runningInput(), r.wakeOperation)
	ready := checkReportContention(t, h)
	h.retryAccepted()
	select {
	case <-ready:
	default:
		t.Fatal("automatic report not released after receipt commit")
	}
	require.That(t, f.d.Counts().NativeSends == 2 && !r.hasDebt(), f.d.Counts())
}

func checkReportContention(t *testing.T, h *handle) chan struct{} {
	t.Helper()
	p := h.s.localPeer(t.Context(), h.logicalID)
	p.explicitReport = true
	v := proto.SubmitParams{OperationID: "second", RouteID: "route", Text: "second"}
	h.routeRequestReady(p, sessionCall{Frame: proto.Frame{Method: proto.MethodSessionSubmit}, submit: &v, wakeAfter: time.Now().UnixNano()})
	result, err := p.awaitLocal()
	require.That(t, routeReason(err, "") == "writer_busy" && h.routes.wakeReady == nil, result, err)
	return parkDelegateWake(t, h, v)
}

func TestDelegateInterruptDuringRequestWrite(t *testing.T) {
	h, d := reviewGuardHandle(t)
	r := &h.routes
	r.requests = []*routeInput{{op: catalog.Operation{ID: "delegated", State: "send_attempting"}}}
	r.sending = &routeInput{
		op:       catalog.Operation{ID: "user", State: "send_attempting", Intent: "steer"},
		dispatch: dispatchAwaitReceipt, admitted: make(chan struct{}),
	}
	call := sessionCall{ref: proto.SessionRef{Operation: "delegated"}}
	parent := h.s.localPeer(t.Context(), "parent")
	h.abortRouteWriter(parent, call)
	require.That(t, !r.stopping && r.stopOperation == "", "parent reserved a session-wide Stop")
	_, err := parent.awaitLocal()
	require.That(t, routeReason(err, "") == "writer_busy", err)

	// A user Stop with the same target still crosses the write barrier.
	h.abortRouteWriter(&peer{ctx: t.Context(), out: make(chan outgoing, 1)}, call)
	close(r.sending.admitted)
	drainControlIdle(t, h)
	h.ops.Wait()
	require.That(t, d.Counts().Stops == 1, d.Counts())
}

func TestStopInterruptedEnd(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		endFirst bool
	}{
		{"unknown-first", driver.ErrDeliveryUnknown, false},
		{"unknown-last", driver.ErrDeliveryUnknown, true},
		{"rejected-first", driver.ErrUnavailable, false},
		{"rejected-last", driver.ErrUnavailable, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, d := stopActor(t, tc.err, false)
			h := f.h
			h.abortRouteWriter(f.p, sessionCall{ref: proto.SessionRef{Operation: "parent"}})
			nextCodexPost(t, h)() // guard
			reply := nextCodexPost(t, h)
			if tc.endFirst {
				h.finishRouteOps("turn", driver.TurnInterrupted)
				require.That(t, h.wakeBlocked() && !h.wakeStopped(1), "wake decided before Stop reply")
				reply()
			} else {
				reply()
				require.That(t, !h.wakeStopped(1), "failed Stop alone fenced wakes")
				// A report can arrive between the abort reply and the turn end.
				// Wait on an unknown stop, but never discard the report on rejection.
				unknown := tc.err == driver.ErrDeliveryUnknown
				require.That(t, h.inputBusy() == unknown && h.wakeBlocked() == unknown, "wrong admission before interrupted end")
				h.finishRouteOps("turn", driver.TurnInterrupted)
			}
			require.That(t, d.stopCalls.Load() == 1 && !h.wakeBlocked())
			require.That(t, h.wakeStopped(1) == (tc.err == driver.ErrDeliveryUnknown), "wrong wake decision after interruption")
		})
	}
}

func TestStopBeforeAcceptedRetry(t *testing.T) {
	for _, mode := range []string{"untargeted", "targeted", "exit"} {
		t.Run(mode, func(t *testing.T) {
			f, d := stopActor(t, driver.ErrDeliveryUnknown, true)
			h := f.h
			ref := proto.SessionRef{}
			if mode != "untargeted" {
				ref.Operation = "parent"
			}
			require.NoError(t, h.checkStopTarget(ref))
			h.abortRouteWriter(f.p, sessionCall{ref: ref})
			drainControlIdle(t, h)
			require.That(t, d.stopCalls.Load() == 1 && !h.wakeStopped(1) && h.wakeBlocked())
			h.routes.earlyEnd = map[string]driver.TurnOutcome{"turn": driver.TurnInterrupted}
			require.That(t, h.checkStopTarget(proto.SessionRef{Operation: "parent"}) == errStaleOperation)
			if mode == "exit" {
				require.NoError(t, h.interruptRouteOperations())
			} else {
				h.retryAccepted()
			}
			op, err := h.s.index.Operation(t.Context(), "parent")
			require.That(t, err == nil && op.State == "failed" && op.Reason == "interrupted" && op.Receipt == "turn", op, err)
			require.That(t, !h.routes.hasDebt() && h.wakeStopped(1) && d.stopCalls.Load() == 1, "lost or repeated Stop across acceptance retry")
		})
	}
}

func TestCompactRejectsDuplicateWithoutPipeline(t *testing.T) {
	d := &controlDriver{
		Fake:     drivertest.New(drivertest.Config{Kind: "pi"}),
		admitted: make(chan struct{}),
		release:  make(chan struct{}),
	}
	f := newCatalogActor(t, d)
	h := f.h
	configureControlCapabilities(t, h, driver.Capabilities{
		Compact: true, CompactInstructions: true, Commands: true, Fork: true,
	})

	require.NoError(t, h.compactRoute(f.p, 1, proto.CompactParams{Instructions: "first"}))
	waitIndexedTitle(t, d.admitted, 3*time.Second, "compact did not cross write barrier")
	meta := h.meta()
	require.That(t, meta.Compacting && meta.Busy && meta.Status == proto.StatusWorking, meta)
	require.That(t, !meta.Actions.Compact && !meta.Actions.CompactInstructions && !meta.Actions.Commands && !meta.Actions.Fork, meta.Actions)

	for _, params := range []proto.CompactParams{{}, {Instructions: "second"}} {
		err := h.compactRoute(f.p, 2, params)
		require.That(t, errors.Is(err, driver.ErrBusy), "duplicate compact did not return busy:", err)
	}
	require.That(t, errors.Is(h.routeCommands(f.p, 3), driver.ErrBusy), "commands during compact did not return busy")
	forkErr := wireErr(h.forkRoute(f.p, 6, proto.SessionForkParams{Session: h.id, Entry: "u1"}))
	require.That(t, forkErr != nil && forkErr.Code == proto.CodeUnavailable && forkErr.Reason == proto.ForkChanged, forkErr)
	require.That(t, d.compactCalls.Load() == 1 && d.commandsCalls.Load() == 0,
		d.compactCalls.Load(), d.commandsCalls.Load())

	d.releaseCompact()
	drainControlIdle(t, h)
	replies := f.replies()
	require.That(t, len(replies) == 1 && replies[1] == nil, replies)
	require.That(t, h.routes.control.phase == controlIdle && d.compactCalls.Load() == 1, h.routes.control, d.compactCalls.Load())
	after := h.meta()
	require.That(t, !after.Compacting && !after.Busy && after.Actions.Compact && after.Actions.CompactInstructions, after)

	// A subsequent sequential compaction succeeds cleanly without lingering state.
	d.mu.Lock()
	d.admitted, d.release = nil, nil
	d.mu.Unlock()
	require.NoError(t, h.compactRoute(f.p, 5, proto.CompactParams{Instructions: "sequential"}))
	drainControlIdle(t, h)
	replies = f.replies()
	require.That(t, len(replies) == 1 && replies[5] == nil && d.compactCalls.Load() == 2, replies, d.compactCalls.Load())
	require.That(t, h.routes.control.phase == controlIdle)
}

func TestCompactAdmissionMatrix(t *testing.T) {
	on := true
	for _, tc := range []struct {
		name       string
		setup      func(*testing.T, *handle, *peer)
		wantCode   string
		wantReason string
	}{
		{
			name: "cold_session",
			setup: func(t *testing.T, h *handle, _ *peer) {
				require.NoError(t, h.routes.writer.Close())
				h.routes.detachWriter()
				h.phase = proto.PhaseCold
			},
			wantCode: proto.CodeUnavailable,
		},
		{
			name: "draft_without_writer",
			setup: func(t *testing.T, h *handle, p *peer) {
				require.NoError(t, h.routes.writer.Close())
				h.routes.detachWriter()
				h.phase = proto.PhaseCold
				h.creation = &sessionCreation{op: "draft-op", creator: p}
			},
			wantCode: proto.CodeUnavailable,
		},
		{
			name: "draft_with_live_writer",
			setup: func(_ *testing.T, h *handle, p *peer) {
				h.creation = &sessionCreation{op: "draft-op", creator: p}
			},
			wantCode: proto.CodeUnavailable,
		},
		{
			name:     "writer_starting",
			setup:    func(_ *testing.T, h *handle, _ *peer) { h.routes.opening = h.source },
			wantCode: proto.CodeBusy,
		},
		{
			name: "control_opening",
			setup: func(t *testing.T, h *handle, _ *peer) {
				require.NoError(t, h.routes.writer.Close())
				h.routes.detachWriter()
				h.phase = proto.PhaseCold
				h.routes.control = routeControl{phase: controlOpening}
			},
			wantCode: proto.CodeBusy,
		},
		{
			name:       "writer_closing",
			setup:      func(_ *testing.T, h *handle, _ *peer) { h.routes.cleanupFenced = true },
			wantCode:   proto.CodeUnavailable,
			wantReason: "binding_closing",
		},
		{
			name: "unresolved_delivery",
			setup: func(_ *testing.T, h *handle, _ *peer) {
				h.routes.pending = []proto.OperationStatus{{OperationID: "u1", State: "unknown"}}
			},
			wantCode:   proto.CodeUnavailable,
			wantReason: "reconciliation_required",
		},
		{
			name: "preparing_input",
			setup: func(_ *testing.T, h *handle, _ *peer) {
				h.routes.sending = &routeInput{op: catalog.Operation{ID: "q1", State: "registered"}}
			},
			wantCode: proto.CodeBusy,
		},
		{
			name:     "pending_approval",
			setup:    func(_ *testing.T, h *handle, _ *peer) { h.interaction.dialogs = map[string]*routeDialog{"d1": {}} },
			wantCode: proto.CodeBusy,
		},
		{
			name:     "native_auto_compaction",
			setup:    func(_ *testing.T, h *handle, _ *peer) { h.routes.live.state.Compacting = &on },
			wantCode: proto.CodeBusy,
		},
		{
			name:       "unsupported_backend",
			setup:      func(t *testing.T, h *handle, _ *peer) { configureControlCapabilities(t, h, driver.Capabilities{}) },
			wantCode:   proto.CodeUnavailable,
			wantReason: "read_only",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &controlDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi"})}
			f := newCatalogActor(t, d)
			h := f.h
			configureControlCapabilities(t, h, driver.Capabilities{
				Compact: true, CompactInstructions: true, Commands: true, Fork: true,
			})
			opensBefore := d.openCalls.Load()
			tc.setup(t, h, f.p)

			meta := h.meta()
			require.That(t, !meta.Actions.Compact && !meta.Actions.CompactInstructions, meta.Actions)
			errResp := wireErr(routeError(h.compactRoute(f.p, 1, proto.CompactParams{})))
			require.That(t, errResp != nil && errResp.Code == tc.wantCode &&
				(tc.wantReason == "" || errResp.Reason == tc.wantReason), errResp)
			require.That(t, d.openCalls.Load() == opensBefore && d.compactCalls.Load() == 0,
				d.openCalls.Load(), d.compactCalls.Load())
			if tc.name == "native_auto_compaction" {
				off := false
				h.routes.live.state.Compacting = &off
				require.That(t, !h.meta().Compacting && h.meta().Actions.Compact, h.meta())
				require.NoError(t, h.compactRoute(f.p, 2, proto.CompactParams{}))
				drainControlIdle(t, h)
				replies := f.replies()
				reply, ok := replies[2]
				require.That(t, ok && reply == nil && len(replies) == 1 && d.compactCalls.Load() == 1, replies, d.compactCalls.Load())
			}
		})
	}
}

func TestCompactFailureAbortAndWriterExitReleaseControlState(t *testing.T) {
	for _, mode := range []string{"failure", "abort", "writer_exit"} {
		t.Run(mode, func(t *testing.T) {
			d := &controlDriver{
				Fake:     drivertest.New(drivertest.Config{Kind: "pi"}),
				admitted: make(chan struct{}),
				release:  make(chan struct{}),
			}
			if mode == "failure" || mode == "abort" {
				d.compactErr = errors.New("compact " + mode)
			}
			f := newCatalogActor(t, d)
			h := f.h
			configureControlCapabilities(t, h, driver.Capabilities{Compact: true, CompactInstructions: true})

			require.NoError(t, h.compactRoute(f.p, 1, proto.CompactParams{}))
			waitIndexedTitle(t, d.admitted, 3*time.Second, "compact did not cross write barrier")
			require.That(t, errors.Is(h.compactRoute(f.p, 2, proto.CompactParams{}), driver.ErrBusy), "duplicate compact accepted")

			switch mode {
			case "failure":
				d.releaseCompact()
				drainControlIdle(t, h)
			case "abort":
				h.abortRouteWriter(f.p, sessionCall{Frame: proto.Frame{ID: 3}})
				drainControlIdle(t, h)
				require.That(t, d.stopCalls.Load() == 1, "abort did not reach writer")
			case "writer_exit":
				require.NoError(t, h.routes.writer.Close())
				drainControlIdle(t, h)
			}

			replies := f.replies()
			require.That(t, replies[1] != nil && d.compactCalls.Load() == 1, replies, d.compactCalls.Load())
			require.That(t, h.routes.control.phase == controlIdle && !h.meta().Compacting && !h.meta().Busy, h.routes.control, h.meta())
			if mode != "writer_exit" {
				d.mu.Lock()
				d.admitted, d.release, d.compactErr = nil, nil, nil
				d.mu.Unlock()
				require.NoError(t, h.compactRoute(f.p, 4, proto.CompactParams{}))
				drainControlIdle(t, h)
				nextReplies := f.replies()
				nextReply, ok := nextReplies[4]
				require.That(t, ok && nextReply == nil && len(nextReplies) == 1 && d.compactCalls.Load() == 2 && h.routes.control.phase == controlIdle,
					nextReplies, d.compactCalls.Load())
			}
		})
	}
}

func TestColdCommandsFailureResumesIdleProbe(t *testing.T) {
	d := &controlDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi"})}
	f := newCatalogActor(t, d)
	h := f.h
	configureControlCapabilities(t, h, driver.Capabilities{Commands: true})
	require.NoError(t, h.routes.writer.Close())
	h.routes.detachWriter()
	h.phase = proto.PhaseCold

	// Make the native open fail, without leaving a writer to clean up.
	proof, err := d.AcquireIdle(t.Context(), h.nativeRef.Key)
	require.NoError(t, err)
	defer proof.Close()
	require.NoError(t, h.routeCommands(f.p, 1))
	h.reconcileIdleTail()
	require.That(t, !h.reconciling, "probe launched during a cold open")
	for h.routes.control.phase != controlIdle {
		nextCodexPost(t, h)()
	}
	require.That(t, h.routes.writer == nil && h.reconciling, "probe not resumed after failed commands open")
}

func TestResumedLiveWriterWithInitialStateCompactingBlocksCompact(t *testing.T) {
	d := &controlDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi"})}
	f := newCatalogActor(t, d)
	h := f.h
	configureControlCapabilities(t, h, driver.Capabilities{Compact: true, CompactInstructions: true, Commands: true})
	// Detach the initial writer, then resume via commands with InitialState.Compacting=true.
	require.NoError(t, h.routes.writer.Close())
	h.routes.detachWriter()
	h.phase = proto.PhaseCold

	on := true
	d.mu.Lock()
	d.initialState = &driver.StateUpdate{Compacting: &on}
	d.mu.Unlock()

	require.NoError(t, h.routeCommands(f.p, 1))
	for h.routes.control.phase != controlIdle || h.inflight > 0 {
		nextCodexPost(t, h)()
	}
	require.That(t, h.routes.writer != nil && h.phase == proto.PhaseLive, h.phase)
	h.routes.presentation = presentationCache{key: presentationKey{id: h.logicalID, cwd: h.state.Cwd, epoch: h.routes.epoch}}
	h.routes.presentation.record(true, false, true)
	meta := h.meta()
	require.That(t, meta.Compacting && !meta.Actions.Compact && !meta.Actions.CompactInstructions, meta)
	require.That(t, errors.Is(h.compactRoute(f.p, 2, proto.CompactParams{Instructions: "live-busy"}), driver.ErrBusy), "compact allowed while resumed writer is natively compacting")
	require.That(t, d.compactCalls.Load() == 0, "native compact called despite InitialState.Compacting=true:", d.compactCalls.Load())

	// Once native compaction finishes, a subsequent compact succeeds cleanly.
	off := false
	h.routes.live.state.Compacting = &off
	require.That(t, !h.meta().Compacting && h.meta().Actions.Compact, h.meta())
	require.NoError(t, h.compactRoute(f.p, 3, proto.CompactParams{Instructions: "after-native"}))
	drainControlIdle(t, h)
	replies := f.replies()
	reply, ok := replies[3]
	require.That(t, ok && reply == nil && d.compactCalls.Load() == 1, replies, d.compactCalls.Load())
}
