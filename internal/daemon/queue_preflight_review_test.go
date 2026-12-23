package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// B1: Pausing and explicitly resuming a non-deferred localRoute head must NOT
// re-publish its shared route selection or overwrite a newer explicit SelectRoute.
func TestUnifiedQueuePauseResumePreservesLaterSelectRoute(t *testing.T) {
	f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{DeferNextSelection: false}, driver.Capabilities{SetThinking: true}, nil, nil)
	v1 := uint64(1)
	st, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "run", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
	})
	require.NoError(t, err)
	require.That(t, st.State == "accepted", st)

	bRoute := f.routes["model-b"].RouteID
	cRoute := f.routes["model-c"].RouteID
	q, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "b-local", RouteID: bRoute, Thinking: "high", LocalRoute: true,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "for-b",
	})
	require.NoError(t, err)
	require.That(t, q.State == "queued", q)

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)

	f.d.mu.Lock()
	f.d.liveGate = drivertest.Gate{Entered: entered, Release: release}
	f.d.mu.Unlock()

	f.settleTurn(t, "run")
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("b-local did not enter LiveModels preflight")
	}

	// Non-deferred writer published B/high (v2) before LiveModels.
	sel, ok := askActor(t.Context(), f.h, func() (s struct {
		route, thinking string
		version         uint64
	}) {
		s.route, s.thinking, s.version = f.h.routes.selected, f.h.routes.thinking, f.h.routes.version
		return s
	})
	require.That(t, ok && sel.route == bRoute && sel.thinking == "high" && sel.version == 2, sel)

	// Another client explicitly selects C/medium -> v3 while B is in LiveModels.
	selErr, ok := askActor(t.Context(), f.h, func() error {
		row, err := f.s.index.SelectRoute(t.Context(), f.h.logicalID, cRoute, "medium", f.h.routes.version)
		if err != nil {
			return err
		}
		f.h.setSelection(row)
		f.h.publish()
		return nil
	})
	require.That(t, ok && selErr == nil, ok, selErr)
	sel, ok = askActor(t.Context(), f.h, func() (s struct {
		route, thinking string
		version         uint64
	}) {
		s.route, s.thinking, s.version = f.h.routes.selected, f.h.routes.thinking, f.h.routes.version
		return s
	})
	require.That(t, ok && sel.route == cRoute && sel.thinking == "medium" && sel.version == 3, sel)

	// Stop pauses B before native write; releasing LiveModels returns B to paused queue.
	abortPeer := &peer{s: f.s, ctx: f.s.ctx, cancel: func() {}, out: make(chan outgoing, 4)}
	_, ok = askActor(t.Context(), f.h, func() bool {
		f.h.routeRequestReady(abortPeer, sessionCall{Frame: proto.Frame{ID: 1, Method: proto.MethodSessionAbort}})
		return true
	})
	require.That(t, ok)
	f.d.mu.Lock()
	f.d.liveGate = drivertest.Gate{}
	f.d.mu.Unlock()
	unblock()

	waitQueueCondition(t, f.h, "b-local requeued paused", func() bool {
		return f.h.routes.paused && f.h.routes.sending == nil && f.h.routes.queue.len() == 1 && f.h.routes.queue.head().op.ID == "b-local"
	})
	require.That(t, f.d.Counts().NativeSends == 1, f.d.Counts())

	// Resume queue: B sends once with its frozen B/high, without overwriting C/medium v3.
	resErr, ok := askActor(t.Context(), f.h, func() error {
		return f.h.resumeQueue(func() error { return f.s.index.CheckTail(t.Context(), f.h.logicalID) })
	})
	require.That(t, ok && resErr == nil, ok, resErr)
	f.settleTurn(t, "b-local")

	dispatches := f.d.Dispatches()
	require.That(t, len(dispatches) == 2, dispatches)
	require.That(t, dispatches[0].OperationID == "run" && dispatches[0].Model == "model-a" && dispatches[0].Thinking == "low", dispatches[0])
	require.That(t, dispatches[1].OperationID == "b-local" && dispatches[1].Model == "model-b" && dispatches[1].Thinking == "high", dispatches[1])

	sel, ok = askActor(t.Context(), f.h, func() (s struct {
		route, thinking string
		version         uint64
	}) {
		s.route, s.thinking, s.version = f.h.routes.selected, f.h.routes.thinking, f.h.routes.version
		return s
	})
	require.That(t, ok && sel.route == cRoute && sel.thinking == "medium" && sel.version == 3,
		"shared selection overwritten on resume:", sel)

	// Verify durable SQLite selection survives daemon restart.
	logicalID := f.h.logicalID
	f.s.cancel()
	f.s.wg.Wait()
	require.That(t, f.s.queueMemory.Load() == 0, f.s.queueMemory.Load())
	reopened, err := catalog.Open(f.dbPath, backend.IndexFormat())
	require.NoError(t, err)
	defer reopened.Close()
	persisted, err := reopened.Get(t.Context(), logicalID)
	require.NoError(t, err)
	require.That(t, persisted.SelectedRoute == cRoute && persisted.Thinking == "medium" && persisted.SelectionVersion == 3, persisted)
}

// B2: Adopted cross-instance handoff followers belong to the destination session
// and must be preserved in the destination's paused queue on Stop, while the
// first handoff leader in an active Redirect transaction must NOT requeue silently.
func TestUnifiedQueueAdoptedHandoffPreservedOnStop(t *testing.T) {
	setupHandoff := func(t *testing.T) (
		s *Server, src *handle, srcDrv, dstDrv *queueTestDriver,
		p1 *peer, routes map[string]proto.ModelRoute, srcLogicalID string,
	) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		cwd := t.TempDir()
		dbPath := filepath.Join(t.TempDir(), "index.sqlite")
		srcFake := drivertest.New(drivertest.Config{
			Kind: "fake", Namespace: "src", ContextBytes: 65536, PublicHistory: []string{"seed", "active"},
			Models: []driver.Model{{Provider: "p", ID: "src-model"}},
		})
		dstFake := drivertest.New(drivertest.Config{
			Kind: "fake", Namespace: "dst", ContextBytes: 65536,
			Models: []driver.Model{{Provider: "p", ID: "dst-model"}},
		})
		srcKey := srcFake.Seed("src-1", cwd, "r1", []driver.Record{{ID: "r1", Role: "user", Text: "seed"}})
		srcDrv = &queueTestDriver{Fake: srcFake}
		dstDrv = &queueTestDriver{Fake: dstFake}
		reg, err := driver.NewRegistry(
			driver.Instance{ID: "src", Kind: "fake", Driver: srcDrv, Health: driver.Ready},
			driver.Instance{ID: "dst", Kind: "fake", Driver: dstDrv, Health: driver.Ready},
		)
		require.NoError(t, err)
		idx, err := catalog.Open(dbPath, backend.IndexFormat())
		require.NoError(t, err)
		s = &Server{
			ctx: ctx, cancel: cancel, backends: reg, index: idx, ledger: idx,
			scanner: catalog.NewScanner(reg, idx, nil),
			handles: map[string]*handle{}, files: map[string]*handle{}, byLogical: map[string]*handle{},
			opening: map[string]chan struct{}{}, peers: map[*peer]bool{},
			cfg: Config{ColdGrace: time.Hour},
		}
		s.settings.Store(&hotSettings{handoffLimit: 32 << 10})
		t.Cleanup(func() {
			cancel()
			s.wg.Wait()
			_ = idx.Close()
		})
		row, _, err := idx.Observe(ctx, "src", driver.Metadata{Key: srcKey, CWD: cwd})
		require.NoError(t, err)
		member, err := idx.NativeRef(ctx, row.ID)
		require.NoError(t, err)
		require.That(t, member.Present())
		dir, err := s.catalogFor(ctx, cwd, "", nil, "")
		require.NoError(t, err)
		routes = map[string]proto.ModelRoute{}
		for _, r := range dir.rows {
			routes[r.BackendID] = r
		}
		row, err = idx.SelectRoute(ctx, row.ID, routes["src"].RouteID, "", 0)
		require.NoError(t, err)

		src = newHandle(s, "", cwd)
		src.logicalID, src.source, src.availability = row.ID, "src", "available"
		src.nativeRef = member
		src.state.ID = srcKey.ID
		src.setSelection(row)
		src.routes.catalog = dir.rows
		src.routes.presentation.read = evidenceCurrent
		src.routes.presentation.verdict = evidenceAllowed
		w, err := src.routes.controller.Open(ctx, reg, "src", driver.OpenRequest{Epoch: 1, CWD: cwd, Resume: &srcKey})
		require.NoError(t, err)
		src.routes.writer, src.routes.writerInstance, src.routes.epoch = w, "src", 1
		src.phase = proto.PhaseLive
		src.watchRoute(w)
		require.NoError(t, s.startHandle(src))

		p1Ctx, p1Cancel := context.WithCancel(ctx)
		p1 = &peer{s: s, ctx: p1Ctx, cancel: p1Cancel, device: "d1", out: make(chan outgoing, 128)}
		_, ok := askActor(ctx, src, func() bool {
			src.subs[p1] = &transcriptWindow{}
			return true
		})
		require.That(t, ok)
		return s, src, srcDrv, dstDrv, p1, routes, row.ID
	}

	submitTo := func(t *testing.T, h *handle, p *peer, v proto.SubmitParams) proto.OperationStatus {
		t.Helper()
		ch := make(chan proto.OperationStatus, 1)
		errCh := make(chan error, 1)
		require.That(t, h.post(func() {
			if err := h.submitInput(p, sessionCall{submit: &v}, func(a any, err error) {
				if err != nil {
					errCh <- err
					return
				}
				ch <- a.(proto.OperationStatus)
			}); err != nil {
				errCh <- err
			}
		}))
		select {
		case st := <-ch:
			return st
		case err := <-errCh:
			t.Fatalf("submit %s failed: %v", v.OperationID, err)
			return proto.OperationStatus{}
		case <-time.After(5 * time.Second):
			t.Fatalf("submit %s timed out", v.OperationID)
			return proto.OperationStatus{}
		}
	}

	t.Run("adopted_follower_pauses_and_resumes_on_destination", func(t *testing.T) {
		s, src, srcDrv, dstDrv, p1, routes, srcLogicalID := setupHandoff(t)
		v1 := uint64(1)
		st := submitTo(t, src, p1, proto.SubmitParams{
			OperationID: "run", RouteID: routes["src"].RouteID, ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
		})
		require.That(t, st.State == "accepted", st)

		h1 := submitTo(t, src, p1, proto.SubmitParams{
			OperationID: "h1", RouteID: routes["dst"].RouteID, LocalRoute: true, ExpectedSelectionVersion: &v1, Intent: "next", Text: "handoff-1",
		})
		h2 := submitTo(t, src, p1, proto.SubmitParams{
			OperationID: "h2", RouteID: routes["dst"].RouteID, LocalRoute: true, ExpectedSelectionVersion: &v1, Intent: "next", Text: "handoff-2",
		})
		require.That(t, h1.State == "queued" && h2.State == "queued", h1, h2)

		// Finish source turn so h1 creates destination and h2 is adopted onto destination.
		srcDrv.Emit(srcDrv.latestBinding(), driver.Event{Kind: driver.TurnEnded, TurnID: "turn-1"})
		waitQueueCondition(t, src, "h1 redirected and h2 detached from source", func() bool {
			return src.routes.sending == nil && src.routes.queue.len() == 0 && len(src.routes.turns) == 0
		})

		h1Op, err := s.index.Operation(t.Context(), "h1")
		require.NoError(t, err)
		dstLogicalID := h1Op.LogicalID
		require.That(t, h1Op.OriginID == srcLogicalID && dstLogicalID != "" && dstLogicalID != srcLogicalID, h1Op)
		dst := s.recoveryHandle(dstLogicalID)
		require.That(t, dst != nil, "missing destination handle")

		waitQueueCondition(t, dst, "h2 adopted onto destination queue", func() bool {
			return dst.routes.queue.len() == 1 && dst.routes.queue.head().op.ID == "h2"
		})

		// Block h2 in destination's LiveModels preflight.
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(unblock)
		dstDrv.mu.Lock()
		dstDrv.liveGate = drivertest.Gate{Entered: entered, Release: release}
		dstDrv.mu.Unlock()

		// Complete h1 on destination so h2 enters model preflight.
		dstDrv.Emit(dstDrv.latestBinding(), driver.Event{Kind: driver.TurnEnded, TurnID: "turn-1"})
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("h2 did not enter destination LiveModels preflight")
		}

		// Stop on destination before h2 writes to native backend.
		abortPeer := &peer{s: s, ctx: s.ctx, cancel: func() {}, out: make(chan outgoing, 4)}
		_, ok := askActor(t.Context(), dst, func() bool {
			dst.routeRequestReady(abortPeer, sessionCall{Frame: proto.Frame{ID: 1, Method: proto.MethodSessionAbort}})
			return true
		})
		require.That(t, ok)
		dstDrv.mu.Lock()
		dstDrv.liveGate = drivertest.Gate{}
		dstDrv.mu.Unlock()
		unblock()

		// h2 must remain queued on paused destination (NOT failed/dispatch_paused).
		waitQueueCondition(t, dst, "h2 preserved in destination paused queue", func() bool {
			return dst.routes.paused && dst.routes.sending == nil && dst.routes.queue.len() == 1 && dst.routes.queue.head().op.ID == "h2"
		})
		h2Op, err := s.index.Operation(t.Context(), "h2")
		require.NoError(t, err)
		require.That(t, h2Op.State == "queued" && h2Op.Reason == "" && h2Op.LogicalID == dstLogicalID && h2Op.OriginID == srcLogicalID, h2Op)
		require.That(t, dstDrv.Counts().NativeSends == 1 && srcDrv.Counts().NativeSends == 1, dstDrv.Counts(), srcDrv.Counts())

		// Resume on destination: h2 dispatches once on destination only, no duplicate create/redirect.
		resErr, ok := askActor(t.Context(), dst, func() error {
			return dst.resumeQueue(func() error { return s.index.CheckTail(t.Context(), dst.logicalID) })
		})
		require.That(t, ok && resErr == nil, ok, resErr)

		waitQueueCondition(t, dst, "h2 accepted on destination", func() bool {
			return len(dst.routes.turns) > 0 && dstDrv.Counts().NativeSends == 2
		})
		dstDrv.Emit(dstDrv.latestBinding(), driver.Event{Kind: driver.TurnEnded, TurnID: "turn-2"})
		waitQueueCondition(t, dst, "h2 settled on destination", func() bool {
			return len(dst.routes.turns) == 0 && dst.routes.sending == nil && dst.routes.queue.len() == 0
		})

		h2Final, err := s.index.Operation(t.Context(), "h2")
		require.NoError(t, err)
		require.That(t, h2Final.State == "completed" && h2Final.LogicalID == dstLogicalID && h2Final.OriginID == srcLogicalID, h2Final)
		require.That(t, dstDrv.Counts().Opened == 1 && dstDrv.Counts().NativeSends == 2 && srcDrv.Counts().NativeSends == 1, dstDrv.Counts(), srcDrv.Counts())
		var dstIDs []string
		for _, in := range dstDrv.Dispatches() {
			dstIDs = append(dstIDs, in.OperationID)
		}
		require.That(t, slices.Equal(dstIDs, []string{"h1", "h2"}), dstIDs)
		srcQ, ok := askActor(t.Context(), src, func() [2]int64 {
			return [2]int64{int64(src.routes.queue.len()), src.routes.queue.bytes}
		})
		require.That(t, ok && srcQ[0] == 0 && srcQ[1] == 0, srcQ)
		dstQ, ok := askActor(t.Context(), dst, func() [2]int64 {
			return [2]int64{int64(dst.routes.queue.len()), dst.routes.queue.bytes}
		})
		require.That(t, ok && dstQ[0] == 0 && dstQ[1] == 0, dstQ)
		require.That(t, s.queueMemory.Load() == 0, s.queueMemory.Load())
	})

	t.Run("initial_handoff_leader_does_not_requeue_on_destination", func(t *testing.T) {
		s, src, srcDrv, dstDrv, p1, routes, _ := setupHandoff(t)
		v1 := uint64(1)
		st := submitTo(t, src, p1, proto.SubmitParams{
			OperationID: "run", RouteID: routes["src"].RouteID, ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
		})
		require.That(t, st.State == "accepted", st)

		h1 := submitTo(t, src, p1, proto.SubmitParams{
			OperationID: "h1", RouteID: routes["dst"].RouteID, LocalRoute: true, ExpectedSelectionVersion: &v1, Intent: "next", Text: "handoff-1",
		})
		h2 := submitTo(t, src, p1, proto.SubmitParams{
			OperationID: "h2", RouteID: routes["dst"].RouteID, LocalRoute: true, ExpectedSelectionVersion: &v1, Intent: "next", Text: "handoff-2",
		})
		require.That(t, h1.State == "queued" && h2.State == "queued", h1, h2)

		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(unblock)
		dstDrv.mu.Lock()
		dstDrv.liveGate = drivertest.Gate{Entered: entered, Release: release}
		dstDrv.mu.Unlock()

		srcDrv.Emit(srcDrv.latestBinding(), driver.Event{Kind: driver.TurnEnded, TurnID: "turn-1"})
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("h1 did not enter destination LiveModels preflight")
		}

		h1Op, err := s.index.Operation(t.Context(), "h1")
		require.NoError(t, err)
		dst := s.recoveryHandle(h1Op.LogicalID)
		require.That(t, dst != nil)

		// Aborting destination while h1 (Redirect leader) is in preflight must fail h1
		// cleanly so source settles destinationResult and cancels h2 rather than stranding source.
		abortPeer := &peer{s: s, ctx: s.ctx, cancel: func() {}, out: make(chan outgoing, 4)}
		_, ok := askActor(t.Context(), dst, func() bool {
			dst.routeRequestReady(abortPeer, sessionCall{Frame: proto.Frame{ID: 1, Method: proto.MethodSessionAbort}})
			return true
		})
		require.That(t, ok)
		dstDrv.mu.Lock()
		dstDrv.liveGate = drivertest.Gate{}
		dstDrv.mu.Unlock()
		unblock()

		waitQueueCondition(t, src, "source settled failed redirect and cancelled follower", func() bool {
			return src.routes.sending == nil && src.routes.queue.len() == 0
		})
		h1Final, err := s.index.Operation(t.Context(), "h1")
		require.NoError(t, err)
		h2Final, err := s.index.Operation(t.Context(), "h2")
		require.NoError(t, err)
		require.That(t, h1Final.State == "failed" && h1Final.Reason == "dispatch_paused", h1Final)
		require.That(t, h2Final.State == "cancelled", h2Final)
		require.That(t, dstDrv.Counts().NativeSends == 0 && s.queueMemory.Load() == 0, dstDrv.Counts(), s.queueMemory.Load())
	})
}

// B3: Documented contract (Option 1): cancelling a non-deferred preflight head
// guarantees zero native prompt dispatch while keeping any shared selection
// already published before LiveModels intact (preserving PR #33 version fencing).
func TestUnifiedQueueCancelPreflightSelectionContract(t *testing.T) {
	f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{DeferNextSelection: false}, driver.Capabilities{SetThinking: true}, nil, nil)
	v1 := uint64(1)
	st, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "run", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
	})
	require.NoError(t, err)
	require.That(t, st.State == "accepted", st)

	bRoute := f.routes["model-b"].RouteID
	q, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "b-cancel", RouteID: bRoute, Thinking: "high", LocalRoute: true,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "cancelled-before-write",
	})
	require.NoError(t, err)
	require.That(t, q.State == "queued", q)

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	f.d.mu.Lock()
	f.d.liveGate = drivertest.Gate{Entered: entered, Release: release}
	f.d.mu.Unlock()

	f.settleTurn(t, "run")
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("b-cancel did not enter LiveModels")
	}

	// Cancel during LiveModels -> zero native prompt sent, selection stays at v2.
	res, ok := askActor(t.Context(), f.h, func() struct {
		st  any
		err error
	} {
		st, err := f.h.cancelRoute("b-cancel")
		return struct {
			st  any
			err error
		}{st, err}
	})
	require.That(t, ok && res.err == nil && res.st.(proto.OperationStatus).State == "cancelled", ok, res)
	unblock()

	require.That(t, f.d.Counts().NativeSends == 1, f.d.Counts())
	// Stale shared submission against v1 is rejected with selection_conflict.
	_, err = f.submitAs(t, f.p2, proto.SubmitParams{
		OperationID: "stale-v1", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "stale",
	})
	require.That(t, errors.Is(err, catalog.ErrSelectionConflict), err)

	// Shared selection remains B/high v2 and a newer selection v3 succeeds cleanly.
	b3State, ok := askActor(t.Context(), f.h, func() (out struct {
		beforeRoute, beforeThinking string
		beforeVer, afterVer         uint64
		err                         error
	}) {
		out.beforeRoute, out.beforeThinking, out.beforeVer = f.h.routes.selected, f.h.routes.thinking, f.h.routes.version
		row, err := f.s.index.SelectRoute(t.Context(), f.h.logicalID, f.routes["model-c"].RouteID, "medium", 2)
		if err != nil {
			out.err = err
			return out
		}
		f.h.setSelection(row)
		out.afterVer = f.h.routes.version
		return out
	})
	require.That(t, ok && b3State.err == nil && b3State.beforeRoute == bRoute && b3State.beforeThinking == "high" && b3State.beforeVer == 2 && b3State.afterVer == 3, b3State)
	require.That(t, f.s.queueMemory.Load() == 0, f.s.queueMemory.Load())
}

// B4: A queued head must be cancellable while its replacement writer is opening
// (r.writer == nil && r.opening != ""), without sending the cancelled input,
// leaking an unmanaged writer, opening a second writer, or breaking FIFO.
func TestUnifiedQueueCancelHeadDuringWriterOpen(t *testing.T) {
	for _, withFollowers := range []bool{true, false} {
		name := "with_followers"
		if !withFollowers {
			name = "solo_head"
		}
		t.Run(name, func(t *testing.T) {
			f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{EOF: driver.ReleaseOnEOF}, driver.Capabilities{SetThinking: true}, nil, nil)
			v1 := uint64(1)
			st, err := f.submitAs(t, f.p1, proto.SubmitParams{
				OperationID: "run", RouteID: f.routes["model-a"].RouteID,
				ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
			})
			require.NoError(t, err)
			require.That(t, st.State == "accepted", st)

			// Pause before settling run so q1 (and q2) stay in queue when writer #1 closes.
			_, ok := askActor(t.Context(), f.h, func() bool {
				f.h.routes.paused = true
				return true
			})
			require.That(t, ok)

			q1, err := f.submitAs(t, f.p1, proto.SubmitParams{
				OperationID: "q1", RouteID: f.routes["model-a"].RouteID,
				ExpectedSelectionVersion: &v1, Intent: "next", Text: "cancel-during-open",
			})
			require.NoError(t, err)
			require.That(t, q1.State == "queued", q1)
			if withFollowers {
				q2, err := f.submitAs(t, f.p1, proto.SubmitParams{
					OperationID: "q2", RouteID: f.routes["model-a"].RouteID,
					ExpectedSelectionVersion: &v1, Intent: "next", Text: "follower-2",
				})
				require.NoError(t, err)
				require.That(t, q2.State == "queued", q2)
			}

			f.settleTurn(t, "run")
			require.NoError(t, f.d.latestBinding().Close())
			waitQueueCondition(t, f.h, "writer #1 released while paused", func() bool {
				return f.h.routes.writer == nil && f.h.routes.paused && !f.h.routes.closing()
			})

			openEntered := make(chan struct{}, 2)
			openRelease := make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(openRelease) }) }
			t.Cleanup(unblock)
			f.d.setOpenGate(drivertest.Gate{Entered: openEntered, Release: openRelease})

			// Resume triggers openRouteWriter for q1 (r.writer == nil, r.opening == "worker").
			resErr, ok := askActor(t.Context(), f.h, func() error {
				return f.h.resumeQueue(func() error { return f.s.index.CheckTail(t.Context(), f.h.logicalID) })
			})
			require.That(t, ok && resErr == nil, ok, resErr)
			select {
			case <-openEntered:
			case <-time.After(3 * time.Second):
				t.Fatal("replacement writer Open did not start")
			}

			// Cancel q1 while replacement writer is still opening.
			cancelRes, ok := askActor(t.Context(), f.h, func() (out struct {
				openingOK bool
				st        any
				err       error
			}) {
				out.openingOK = f.h.routes.writer == nil && f.h.routes.opening != "" && f.h.routes.sending != nil && f.h.routes.sending.op.ID == "q1"
				out.st, out.err = f.h.cancelRoute("q1")
				return out
			})
			require.That(t, ok && cancelRes.openingOK && cancelRes.err == nil && cancelRes.st.(proto.OperationStatus).State == "cancelled", ok, cancelRes)

			if withFollowers {
				// Submitting q3 while Open is still in progress must queue cleanly behind q2, never racing reserveResume.
				q3, err := f.submitAs(t, f.p2, proto.SubmitParams{
					OperationID: "q3", RouteID: f.routes["model-a"].RouteID,
					ExpectedSelectionVersion: &v1, Intent: "next", Text: "follower-3",
				})
				require.NoError(t, err)
				require.That(t, q3.State == "queued", q3)
			}

			// Verify opening slot was NOT reused and no second Open started.
			require.That(t, f.d.openCount.Load() == 2, f.d.openCount.Load())

			// Release Open: writer #2 attaches cleanly, q1 is NEVER sent, followers run FIFO on epoch 2.
			f.d.setOpenGate(drivertest.Gate{})
			unblock()

			if withFollowers {
				f.settleTurn(t, "q2")
				f.settleTurn(t, "q3")
				var ids []string
				for _, in := range f.d.Dispatches() {
					ids = append(ids, in.OperationID)
				}
				require.That(t, slices.Equal(ids, []string{"run", "q2", "q3"}), ids)
			} else {
				waitQueueCondition(t, f.h, "writer #2 attached cleanly and idle", func() bool {
					return f.h.routes.writer != nil && f.h.routes.epoch == 2 && f.h.routes.opening == "" &&
						f.h.routes.sending == nil && f.h.phase == proto.PhaseLive
				})
				require.That(t, f.d.Counts().NativeSends == 1, f.d.Counts())
			}

			q1Op, err := f.s.index.Operation(t.Context(), "q1")
			require.NoError(t, err)
			require.That(t, q1Op.State == "cancelled", q1Op)
			require.That(t, f.d.openCount.Load() == 2 && f.d.Counts().Opened == 2, f.d.openCount.Load(), f.d.Counts())
			require.That(t, f.s.queueMemory.Load() == 0, f.s.queueMemory.Load())

			// Shutdown must cleanly release writer #2 (no unmanaged writer left behind, never >1 writer).
			f.s.cancel()
			f.s.wg.Wait()
			require.That(t, f.d.Counts().Writers == 0 && f.d.Counts().MaxWriters == 1, f.d.Counts())
		})
	}
}

// B5: Cross-session saturation of the global 64 MiB queue budget during preflight
// must NEVER prevent a previously queued head from returning to its queue on
// Abort, CheckNext ErrBusy, or dispatch permit write failure readback.
func TestUnifiedQueueGlobalQuotaPreservedAcrossPreflight(t *testing.T) {
	for _, trigger := range []string{"abort", "check_next_busy", "permit_readback"} {
		t.Run(trigger, func(t *testing.T) {
			entered := make(chan struct{}, 1)
			release := make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			t.Cleanup(unblock)

			var armed atomic.Bool
			var busyOnce atomic.Bool
			policy := driver.ExecutionPolicy{}
			var checkNext func(context.Context) error
			if trigger == "check_next_busy" {
				policy.DeferNextSelection = true
				checkNext = func(ctx context.Context) error {
					if armed.Load() && busyOnce.CompareAndSwap(false, true) {
						select {
						case entered <- struct{}{}:
						case <-ctx.Done():
							return ctx.Err()
						}
						select {
						case <-release:
							return driver.ErrBusy
						case <-ctx.Done():
							return ctx.Err()
						}
					}
					return nil
				}
			}

			f := newUnifiedQueueFixture(t, policy, driver.Capabilities{SetThinking: true}, checkNext, nil)
			v1 := uint64(1)
			st, err := f.submitAs(t, f.p1, proto.SubmitParams{
				OperationID: "run", RouteID: f.routes["model-a"].RouteID,
				ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
			})
			require.NoError(t, err)
			require.That(t, st.State == "accepted", st)

			q1, err := f.submitAs(t, f.p1, proto.SubmitParams{
				OperationID: "q1", RouteID: f.routes["model-a"].RouteID,
				ExpectedSelectionVersion: &v1, Intent: "next", Text: "must-keep-global-quota",
			})
			require.NoError(t, err)
			require.That(t, q1.State == "queued", q1)

			var q1Bytes int64
			_, ok := askActor(t.Context(), f.h, func() bool {
				q1Bytes = f.h.routes.queue.head().bytes
				return true
			})
			require.That(t, ok && q1Bytes > 0)

			if trigger != "check_next_busy" {
				f.d.mu.Lock()
				f.d.liveGate = drivertest.Gate{Entered: entered, Release: release}
				f.d.mu.Unlock()
			}
			armed.Store(true)
			f.settleTurn(t, "run")

			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("q1 did not enter preflight gate")
			}

			// Simulate other sessions filling the ENTIRE remaining global 64 MiB queue budget.
			require.That(t, f.s.queueMemory.Load() == q1Bytes, "preflight head lost its global quota:", f.s.queueMemory.Load(), q1Bytes)
			otherSessionsBytes := serverQueueBytes - q1Bytes
			require.That(t, f.s.queueMemory.Add(otherSessionsBytes) == serverQueueBytes)
			t.Cleanup(func() {
				if otherSessionsBytes > 0 {
					f.s.queueMemory.Add(-otherSessionsBytes)
					otherSessionsBytes = 0
				}
			})

			switch trigger {
			case "abort":
				abortPeer := &peer{s: f.s, ctx: f.s.ctx, cancel: func() {}, out: make(chan outgoing, 4)}
				_, ok = askActor(t.Context(), f.h, func() bool {
					f.h.routeRequestReady(abortPeer, sessionCall{Frame: proto.Frame{ID: 1, Method: proto.MethodSessionAbort}})
					return true
				})
				require.That(t, ok)
				f.d.mu.Lock()
				f.d.liveGate = drivertest.Gate{}
				f.d.mu.Unlock()
				unblock()
				waitQueueCondition(t, f.h, "q1 returned paused despite global 64 MiB full", func() bool {
					return f.h.routes.paused && f.h.routes.sending == nil && f.h.routes.queue.len() == 1 && f.h.routes.queue.head().op.ID == "q1"
				})

			case "check_next_busy":
				unblock()
				waitQueueCondition(t, f.h, "q1 returned for retry despite global 64 MiB full", func() bool {
					return f.h.routes.sending == nil && f.h.routes.queue.len() == 1 && f.h.routes.queue.head().op.ID == "q1"
				})
				_, ok = askActor(t.Context(), f.h, func() bool {
					f.h.routes.paused = true
					f.h.clearPreflightRetry()
					return true
				})
				require.That(t, ok)

			case "permit_readback":
				// Fail AdvanceOperation(..., "send_attempting") once so dispatchWriteFailed runs readPermit readback.
				f.ledger.set(&reviewFaultLedger{routeLedger: f.ledger.base, id: "q1", state: "send_attempting"})
				f.d.mu.Lock()
				f.d.liveGate = drivertest.Gate{}
				f.d.mu.Unlock()
				unblock()
				waitQueueCondition(t, f.h, "q1 restored via permit readback despite global 64 MiB full", func() bool {
					return f.h.routes.paused && f.h.routes.sending == nil && f.h.routes.queue.len() == 1 && f.h.routes.queue.head().op.ID == "q1"
				})
				f.ledger.reset()
			}

			// Verify q1 is STILL queued, global quota stayed strictly <= 64 MiB (exact == 64 MiB), no native send happened.
			q1Op, err := f.s.index.Operation(t.Context(), "q1")
			require.NoError(t, err)
			require.That(t, q1Op.State == "queued" && q1Op.Reason == "", q1Op)
			require.That(t, f.s.queueMemory.Load() == serverQueueBytes && f.d.Counts().NativeSends == 1, f.s.queueMemory.Load(), f.d.Counts())

			// Resume dispatches q1 once and releases q1Bytes cleanly.
			resErr, ok := askActor(t.Context(), f.h, func() error {
				return f.h.resumeQueue(func() error { return f.s.index.CheckTail(t.Context(), f.h.logicalID) })
			})
			require.That(t, ok && resErr == nil, ok, resErr)
			f.settleTurn(t, "q1")

			f.s.queueMemory.Add(-otherSessionsBytes)
			otherSessionsBytes = 0
			require.That(t, f.d.Counts().NativeSends == 2 && f.s.queueMemory.Load() == 0, f.d.Counts(), f.s.queueMemory.Load())
		})
	}
}

// B6: Cancelling preflight heads must cancel their background model queries and
// bound abandoned probes so repeated cancellations never exhaust the 8 model
// probe slots, never prematurely release active slots, never close the shared
// writer, and never block unrelated model directory calls.
func TestUnifiedQueueCancelPreflightDoesNotExhaustModelProbes(t *testing.T) {
	t.Run("ctx_aware_adapter_10_cancellations", func(t *testing.T) {
		f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{}, driver.Capabilities{SetThinking: true}, nil, nil)
		v1 := uint64(1)
		st, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: "run", RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
		})
		require.NoError(t, err)
		require.That(t, st.State == "accepted", st)

		entered := make(chan struct{}, 16)
		var blockProbes atomic.Bool
		blockProbes.Store(true)
		var ctxCanceled atomic.Int32
		f.d.setLiveModelsFn(func(ctx context.Context, display *driver.ModelList) ([]driver.RouteModel, error) {
			if blockProbes.Load() {
				entered <- struct{}{}
				<-ctx.Done()
				ctxCanceled.Add(1)
				return nil, ctx.Err()
			}
			return f.d.Fake.RouteModels(ctx, f.cwd)
		})

		// Queue initial 8 inputs, then enqueue q9..q11 as earlier heads are cancelled (> 8 probe slots).
		for i := 1; i <= 8; i++ {
			id := "q" + strconv.Itoa(i)
			q, err := f.submitAs(t, f.p1, proto.SubmitParams{
				OperationID: id, RouteID: f.routes["model-a"].RouteID,
				ExpectedSelectionVersion: &v1, Intent: "next", Text: id,
			})
			require.NoError(t, err)
			require.That(t, q.State == "queued", id, q)
		}
		f.settleTurn(t, "run")

		// Cancel q1..q10 one by one as each enters LiveModels, enqueuing q9..q11 along the way.
		nextSubmit := 9
		for i := 1; i <= 10; i++ {
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatalf("q%d did not enter LiveModels", i)
			}
			if i == 10 {
				blockProbes.Store(false)
			}
			id := "q" + strconv.Itoa(i)
			cancelRes, ok := askActor(t.Context(), f.h, func() struct {
				st  any
				err error
			} {
				st, err := f.h.cancelRoute(id)
				return struct {
					st  any
					err error
				}{st, err}
			})
			require.That(t, ok && cancelRes.err == nil && cancelRes.st.(proto.OperationStatus).State == "cancelled", id, ok, cancelRes)
			if nextSubmit <= 11 {
				newID := "q" + strconv.Itoa(nextSubmit)
				nextSubmit++
				q, err := f.submitAs(t, f.p1, proto.SubmitParams{
					OperationID: newID, RouteID: f.routes["model-a"].RouteID,
					ExpectedSelectionVersion: &v1, Intent: "next", Text: newID,
				})
				require.NoError(t, err)
				require.That(t, q.State == "queued", newID, q)
			}
		}

		// q11 must succeed without hitting model_catalog_unavailable, on the SAME writer (epoch 1).
		f.settleTurn(t, "q11")
		require.That(t, ctxCanceled.Load() == 10, ctxCanceled.Load())
		require.That(t, f.d.Counts().NativeSends == 2 && f.d.Counts().Opened == 1 && f.s.queueMemory.Load() == 0, f.d.Counts(), f.s.queueMemory.Load())
		var ids []string
		for _, in := range f.d.Dispatches() {
			ids = append(ids, in.OperationID)
		}
		require.That(t, slices.Equal(ids, []string{"run", "q11"}), ids)
	})

	t.Run("stuck_adapter_ignoring_ctx_bounds_abandoned_probes", func(t *testing.T) {
		f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{}, driver.Capabilities{SetThinking: true}, nil, nil)
		v1 := uint64(1)
		st, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: "run", RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
		})
		require.NoError(t, err)
		require.That(t, st.State == "accepted", st)

		entered := make(chan struct{}, 16)
		unblockStuck := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(unblockStuck) }) }
		t.Cleanup(unblock)
		var liveCalls atomic.Int32

		f.d.setLiveModelsFn(func(ctx context.Context, display *driver.ModelList) ([]driver.RouteModel, error) {
			if liveCalls.Add(1) == 1 {
				// Deliberately ignore ctx.Done() on the first probe to test hard bounding.
				entered <- struct{}{}
				<-unblockStuck
				return nil, errors.New("late abandoned probe error")
			}
			return f.d.Fake.RouteModels(ctx, f.cwd)
		})

		// Queue q1..q8, settle run so q1 starts the stuck LiveModels probe.
		for i := 1; i <= 8; i++ {
			id := "q" + strconv.Itoa(i)
			q, err := f.submitAs(t, f.p1, proto.SubmitParams{
				OperationID: id, RouteID: f.routes["model-a"].RouteID,
				ExpectedSelectionVersion: &v1, Intent: "next", Text: id,
			})
			require.NoError(t, err)
			require.That(t, q.State == "queued", id, q)
		}
		f.settleTurn(t, "run")
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("q1 did not enter stuck LiveModels")
		}

		// Cancel q1..q8 while q1's stuck probe is STILL running, then submit q9.
		for i := 1; i <= 8; i++ {
			id := "q" + strconv.Itoa(i)
			cancelRes, ok := askActor(t.Context(), f.h, func() struct {
				st  any
				err error
			} {
				st, err := f.h.cancelRoute(id)
				return struct {
					st  any
					err error
				}{st, err}
			})
			require.That(t, ok && cancelRes.err == nil && cancelRes.st.(proto.OperationStatus).State == "cancelled", id, ok, cancelRes)
		}
		q9, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: "q9", RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: "after-stuck-cancels",
		})
		require.NoError(t, err)
		require.That(t, q9.State == "queued", q9)

		// At most 1 probe was launched (never exhausting 8 slots); another client's model lookup succeeds immediately!
		require.That(t, liveCalls.Load() == 1, liveCalls.Load())
		dir, err := f.s.catalogFor(t.Context(), f.cwd, "", nil, "worker")
		require.NoError(t, err)
		require.That(t, len(dir.rows) == 3, dir.rows)

		// Unblocking the stuck probe releases its slot, discards its late error, and automatically pumps q9.
		unblock()
		f.settleTurn(t, "q9")
		require.That(t, f.d.Counts().NativeSends == 2 && f.d.Counts().Opened == 1 && f.s.queueMemory.Load() == 0, f.d.Counts(), f.s.queueMemory.Load())
		var ids []string
		for _, in := range f.d.Dispatches() {
			ids = append(ids, in.OperationID)
		}
		require.That(t, slices.Equal(ids, []string{"run", "q9"}), ids)
	})
}

// B7: Read-only preflight failures caused by writer closure (LiveModels ErrClosed)
// or timeout after Stop (CheckNext deadline after Abort) must preserve the queued
// head on the paused queue, while identity loss remains strictly fail-closed.
func TestUnifiedQueueWriterClosedOrAbortedDuringReadOnlyPreflight(t *testing.T) {
	t.Run("abort_during_live_models_err_closed", func(t *testing.T) {
		f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{EOF: driver.ReleaseOnEOF}, driver.Capabilities{SetThinking: true}, nil, nil)
		v1 := uint64(1)
		st, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: "run", RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
		})
		require.NoError(t, err)
		require.That(t, st.State == "accepted", st)

		q1, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: "q1", RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: "survives-live-closed",
		})
		require.NoError(t, err)
		require.That(t, q1.State == "queued", q1)

		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(unblock)
		var first atomic.Bool
		first.Store(true)
		f.d.setLiveModelsFn(func(ctx context.Context, display *driver.ModelList) ([]driver.RouteModel, error) {
			if first.CompareAndSwap(true, false) {
				entered <- struct{}{}
				<-release
				return nil, driver.ErrClosed
			}
			return f.d.Fake.RouteModels(ctx, f.cwd)
		})

		f.settleTurn(t, "run")
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("q1 did not enter LiveModels")
		}

		// Abort races with LiveModels returning driver.ErrClosed before stream EOF.
		abortPeer := &peer{s: f.s, ctx: f.s.ctx, cancel: func() {}, out: make(chan outgoing, 4)}
		_, ok := askActor(t.Context(), f.h, func() bool {
			f.h.routeRequestReady(abortPeer, sessionCall{Frame: proto.Frame{ID: 1, Method: proto.MethodSessionAbort}})
			return true
		})
		require.That(t, ok)
		unblock()

		waitQueueCondition(t, f.h, "q1 preserved paused after LiveModels ErrClosed", func() bool {
			return f.h.routes.paused && f.h.routes.sending == nil && f.h.routes.queue.len() == 1 && f.h.routes.queue.head().op.ID == "q1"
		})
		op, err := f.s.index.Operation(t.Context(), "q1")
		require.NoError(t, err)
		require.That(t, op.State == "queued" && op.Reason == "", op)
		require.That(t, f.d.Counts().NativeSends == 1, f.d.Counts())

		// Explicit resume dispatches q1 once cleanly.
		resErr, ok := askActor(t.Context(), f.h, func() error {
			return f.h.resumeQueue(func() error { return f.s.index.CheckTail(t.Context(), f.h.logicalID) })
		})
		require.That(t, ok && resErr == nil, ok, resErr)
		f.settleTurn(t, "q1")
		require.That(t, f.d.Counts().NativeSends == 2 && f.s.queueMemory.Load() == 0, f.d.Counts(), f.s.queueMemory.Load())
	})

	t.Run("abort_during_check_next_deadline", func(t *testing.T) {
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(unblock)
		var armed atomic.Bool
		var failOnce atomic.Bool
		checkNext := func(ctx context.Context) error {
			if armed.Load() && failOnce.CompareAndSwap(false, true) {
				entered <- struct{}{}
				<-release
				return context.DeadlineExceeded
			}
			return nil
		}

		f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{DeferNextSelection: true}, driver.Capabilities{SetThinking: true}, checkNext, nil)
		v1 := uint64(1)
		st, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: "run", RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
		})
		require.NoError(t, err)
		require.That(t, st.State == "accepted", st)

		q1, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: "q1", RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: "survives-abort-deadline",
		})
		require.NoError(t, err)
		require.That(t, q1.State == "queued", q1)

		armed.Store(true)
		f.settleTurn(t, "run")
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("q1 did not enter CheckNext")
		}

		abortPeer := &peer{s: f.s, ctx: f.s.ctx, cancel: func() {}, out: make(chan outgoing, 4)}
		_, ok := askActor(t.Context(), f.h, func() bool {
			f.h.routeRequestReady(abortPeer, sessionCall{Frame: proto.Frame{ID: 1, Method: proto.MethodSessionAbort}})
			return true
		})
		require.That(t, ok)
		unblock()

		waitQueueCondition(t, f.h, "q1 preserved paused after Abort + CheckNext deadline", func() bool {
			return f.h.routes.paused && f.h.routes.sending == nil && f.h.routes.queue.len() == 1 && f.h.routes.queue.head().op.ID == "q1"
		})
		op, err := f.s.index.Operation(t.Context(), "q1")
		require.NoError(t, err)
		require.That(t, op.State == "queued" && op.Reason == "", op)
		require.That(t, f.d.Counts().NativeSends == 1, f.d.Counts())

		resErr, ok := askActor(t.Context(), f.h, func() error {
			return f.h.resumeQueue(func() error { return f.s.index.CheckTail(t.Context(), f.h.logicalID) })
		})
		require.That(t, ok && resErr == nil, ok, resErr)
		f.settleTurn(t, "q1")
		require.That(t, f.d.Counts().NativeSends == 2 && f.s.queueMemory.Load() == 0, f.d.Counts(), f.s.queueMemory.Load())
	})

	t.Run("identity_loss_remains_fail_closed_even_when_paused", func(t *testing.T) {
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(unblock)
		var armed atomic.Bool
		checkNext := func(ctx context.Context) error {
			if armed.Load() {
				entered <- struct{}{}
				<-release
				return driver.ErrHistory
			}
			return nil
		}

		f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{DeferNextSelection: true}, driver.Capabilities{SetThinking: true}, checkNext, nil)
		v1 := uint64(1)
		st, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: "run", RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
		})
		require.NoError(t, err)
		require.That(t, st.State == "accepted", st)

		q1, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: "q1", RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: "identity-lost",
		})
		require.NoError(t, err)
		require.That(t, q1.State == "queued", q1)

		armed.Store(true)
		f.settleTurn(t, "run")
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("q1 did not enter CheckNext")
		}

		// Even if Abort sets paused, identity loss must remain fail-closed (not requeued).
		abortPeer := &peer{s: f.s, ctx: f.s.ctx, cancel: func() {}, out: make(chan outgoing, 4)}
		_, ok := askActor(t.Context(), f.h, func() bool {
			f.h.routeRequestReady(abortPeer, sessionCall{Frame: proto.Frame{ID: 1, Method: proto.MethodSessionAbort}})
			return true
		})
		require.That(t, ok)
		unblock()

		waitQueueCondition(t, f.h, "q1 failed closed on identity loss", func() bool {
			return f.h.routes.sending == nil && f.h.routes.queue.len() == 0
		})
		op, err := f.s.index.Operation(t.Context(), "q1")
		require.NoError(t, err)
		require.That(t, op.State == "failed" && op.Reason == "writer_unavailable", op)
		require.That(t, f.d.Counts().NativeSends == 1 && f.s.queueMemory.Load() == 0, f.d.Counts(), f.s.queueMemory.Load())
	})
}

// B11: Cancelling the sole queued preflight head while its old model probe is
// still exiting must still automatically dispatch a subsequent submission once
// the old probe finishes (zero lost wakeup).
func TestUnifiedQueueCancelOnlyHeadAutoDispatchesNext(t *testing.T) {
	f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{}, driver.Capabilities{SetThinking: true}, nil, nil)
	v1 := uint64(1)
	st, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "run", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
	})
	require.NoError(t, err)
	require.That(t, st.State == "accepted", st)

	q1, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "q1", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "only-head",
	})
	require.NoError(t, err)
	require.That(t, q1.State == "queued", q1)

	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	var liveCalls atomic.Int32
	f.d.setLiveModelsFn(func(ctx context.Context, display *driver.ModelList) ([]driver.RouteModel, error) {
		if liveCalls.Add(1) == 1 {
			entered <- struct{}{}
			// Keep the first probe exiting slowly (ignoring ctx.Done) until q2 is submitted.
			<-release
			return f.d.Fake.RouteModels(context.Background(), f.cwd)
		}
		return f.d.Fake.RouteModels(ctx, f.cwd)
	})

	f.settleTurn(t, "run")
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("q1 did not enter LiveModels")
	}

	// Cancel q1 while the waiting queue is otherwise empty and q1's probe is still running.
	cancelRes, ok := askActor(t.Context(), f.h, func() (out struct {
		st  any
		err error
	}) {
		out.st, out.err = f.h.cancelRoute("q1")
		return out
	})
	require.That(t, ok && cancelRes.err == nil && cancelRes.st.(proto.OperationStatus).State == "cancelled", ok, cancelRes)

	// Submit q2 BEFORE q1's old probe finishes; q2 must queue behind the live probe.
	q2, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "q2", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "must-auto-dispatch",
	})
	require.NoError(t, err)
	require.That(t, q2.State == "queued", q2)

	// Releasing q1's probe must wake and dispatch q2 automatically without any extra user action.
	unblock()
	f.settleTurn(t, "q2")

	q1Op, err := f.s.index.Operation(t.Context(), "q1")
	require.NoError(t, err)
	q2Op, err := f.s.index.Operation(t.Context(), "q2")
	require.NoError(t, err)
	require.That(t, q1Op.State == "cancelled" && q2Op.State == "completed", q1Op, q2Op)

	var ids []string
	for _, in := range f.d.Dispatches() {
		ids = append(ids, in.OperationID)
	}
	require.That(t, slices.Equal(ids, []string{"run", "q2"}), ids)
	require.That(t, f.h.routes.preflightProbes.Load() == 0 && f.s.queueMemory.Load() == 0,
		f.h.routes.preflightProbes.Load(), f.s.queueMemory.Load())
}

// B12 / B18: When the same routeInput is requeued and re-enters preflight on
// the SAME writer and SAME epoch (e.g. after a non-terminal BindingError), a
// late callback from the superseded CheckNext attempt must neither fail
// (context.Canceled) nor prematurely authorize dispatch (nil) of the new attempt.
// Uses manual actor-mailbox stepping so the stale CheckNext callback closure is
// captured and invoked synchronously while CheckNext #2 is still blocked (zero
// scheduling window, zero sleep).
func TestUnifiedQueueStaleCheckNextCannotPolluteNewAttempt(t *testing.T) {
	for _, staleReturnsNil := range []bool{false, true} {
		name := "old_returns_canceled"
		if staleReturnsNil {
			name = "old_returns_nil"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			cwd := t.TempDir()
			check1Release := make(chan struct{})
			check2Entered := make(chan struct{}, 1)
			check2Release := make(chan struct{})
			var release1Once, release2Once sync.Once
			unblock1 := func() { release1Once.Do(func() { close(check1Release) }) }
			unblock2 := func() { release2Once.Do(func() { close(check2Release) }) }

			var checkCalls atomic.Int32
			checkNext := func(cctx context.Context) error {
				switch checkCalls.Add(1) {
				case 1:
					<-check1Release
					if staleReturnsNil {
						return nil
					}
					return cctx.Err()
				case 2:
					check2Entered <- struct{}{}
					<-check2Release
					return nil
				default:
					return nil
				}
			}

			models := []driver.RouteModel{
				{Model: driver.Model{Provider: "prov", ID: "model-a"}, Thinking: []string{"low", "high"}},
			}
			fake := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "scope", RouteModels: models})
			key := fake.Seed("sess-1", cwd, "", nil)
			drv := &queueTestDriver{
				Fake:      fake,
				policy:    driver.ExecutionPolicy{DeferNextSelection: true},
				checkNext: checkNext,
			}
			reg, err := driver.NewRegistry(driver.Instance{
				ID: "worker", Kind: "fake", Driver: drv, Health: driver.Ready,
				Capabilities: driver.Capabilities{SetThinking: true},
			})
			require.NoError(t, err)
			idx, err := catalog.Open("", backend.IndexFormat())
			require.NoError(t, err)
			t.Cleanup(func() { _ = idx.Close() })

			s := &Server{
				ctx: ctx, backends: reg, index: idx, ledger: idx,
				scanner: catalog.NewScanner(reg, idx, nil),
				handles: map[string]*handle{}, files: map[string]*handle{}, byLogical: map[string]*handle{},
				opening: map[string]chan struct{}{}, peers: map[*peer]bool{},
			}
			row, _, err := idx.Observe(ctx, "worker", driver.Metadata{Key: key, CWD: cwd})
			require.NoError(t, err)
			member, err := idx.NativeRef(ctx, row.ID)
			require.NoError(t, err)
			require.That(t, member.Present())
			dir, err := s.catalogFor(ctx, cwd, "", nil, "worker")
			require.NoError(t, err)
			row, err = idx.SelectRoute(ctx, row.ID, dir.rows[0].RouteID, "low", 0)
			require.NoError(t, err)

			h := newHandle(s, "", cwd)
			h.logicalID, h.source, h.availability = row.ID, "worker", "available"
			h.nativeRef = member
			h.state.ID = key.ID
			h.setSelection(row)
			h.routes.catalog = dir.rows
			h.routes.presentation.read = evidenceLoading // keep presentation reads off h.inbox
			h.routes.presentation.verdict = evidenceAllowed
			w, err := h.routes.controller.Open(ctx, reg, "worker", driver.OpenRequest{Epoch: 1, CWD: cwd, Resume: &key})
			require.NoError(t, err)
			h.routes.writer, h.routes.writerInstance, h.routes.epoch = w, "worker", 1
			h.phase = proto.PhaseLive
			h.watchRoute(w)
			nextCodexPost(t, h)() // drain initial IdentityReady event
			t.Cleanup(func() {
				unblock1()
				unblock2()
				close(h.done)
				_ = w.Close()
				h.ops.Wait()
			})

			// Enqueue q1 directly as queued and take it into CheckNext #1 via pumpRoute.
			j := &routeInput{
				op: catalog.Operation{
					ID: "q1", LogicalID: row.ID, Route: dir.rows[0].RouteID,
					Thinking: "low", Version: row.SelectionVersion, Intent: "next", Kind: "submit", State: "queued",
				},
				member: member,
				route:  dir.rows[0],
				v:      proto.SubmitParams{Intent: "next", Text: "rechecked-same-writer"},
				bytes:  16,
			}
			j.op, _, err = idx.RegisterOperation(ctx, j.op, []byte("rechecked-same-writer"))
			require.NoError(t, err)
			require.That(t, h.routes.queue.reserve(j))
			h.routes.queue.appendReserved(j)

			h.pumpRoute()
			// Step LiveModels #1 callback so q1 enters CheckNext #1.
			nextCodexPost(t, h)()
			require.That(t, h.routes.sending == j && j.dispatch == dispatchPreparing && h.routes.epoch == 1)

			// Interrupt on the SAME live writer (same as BindingError handler): requeues q1 paused.
			require.NoError(t, h.interruptRouteOperations())
			h.routes.paused = true
			require.That(t, h.routes.writer == w && h.routes.epoch == 1 && h.routes.sending == nil &&
				h.routes.queue.len() == 1 && h.routes.queue.head() == j)

			// Release CheckNext #1 and capture its EXACT actor callback closure off h.inbox.
			unblock1()
			staleCheck1 := nextCodexPost(t, h)

			// Resume q1 on the SAME writer & epoch=1: step LiveModels #2 so q1 blocks in CheckNext #2.
			require.NoError(t, h.resumeQueue(func() error { return idx.CheckTail(ctx, row.ID) }))
			nextCodexPost(t, h)() // LiveModels #2 -> enters CheckNext #2
			select {
			case <-check2Entered:
			case <-time.After(3 * time.Second):
				t.Fatal("q1 did not enter CheckNext #2")
			}

			// Synchronously execute the captured superseded CheckNext #1 callback while CheckNext #2 is blocked!
			staleCheck1()

			// q1 MUST still be waiting in dispatchPreparing on epoch 1 with 0 native sends.
			require.That(t, h.routes.sending == j && j.dispatch == dispatchPreparing && j.op.State == "queued" &&
				h.routes.epoch == 1 && drv.Counts().NativeSends == 0,
				"stale CheckNext polluted active attempt:", j.dispatch, j.op, drv.Counts())

			// Release CheckNext #2 -> step its callback -> q1 enters send_attempting and sends once.
			unblock2()
			nextCodexPost(t, h)() // CheckNext #2 -> writeBound
			require.That(t, h.routes.sending == j && j.dispatch == dispatchAwaitReceipt && j.op.State == "send_attempting", j.op)
			for h.routes.sending == j {
				nextCodexPost(t, h)() // ACK (possibly preceded by TurnStarted)
			}
			op, err := idx.Operation(ctx, "q1")
			require.NoError(t, err)
			require.That(t, op.State == "accepted" && drv.Counts().Opened == 1 && drv.Counts().NativeSends == 1 &&
				s.queueMemory.Load() == 0, op, drv.Counts(), s.queueMemory.Load())
		})
	}
}

// B13: After cancelling a queued head while its replacement writer is opening,
// a force session.close MUST NOT falsely succeed while the Open reservation is
// still in flight and later attach a live writer.
func TestUnifiedQueueForceCloseDuringOpenRefusesUntilAttached(t *testing.T) {
	f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{EOF: driver.ReleaseOnEOF}, driver.Capabilities{SetThinking: true}, nil, nil)
	v1 := uint64(1)
	st, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "run", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
	})
	require.NoError(t, err)
	require.That(t, st.State == "accepted", st)

	_, ok := askActor(t.Context(), f.h, func() bool {
		f.h.routes.paused = true
		return true
	})
	require.That(t, ok)

	q1, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "q1", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "cancel-before-force-close",
	})
	require.NoError(t, err)
	require.That(t, q1.State == "queued", q1)

	f.settleTurn(t, "run")
	require.NoError(t, f.d.latestBinding().Close())
	waitQueueCondition(t, f.h, "writer #1 released while paused", func() bool {
		return f.h.routes.writer == nil && f.h.routes.paused && !f.h.routes.closing()
	})

	openEntered := make(chan struct{}, 2)
	openRelease := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(openRelease) }) }
	t.Cleanup(unblock)
	f.d.setOpenGate(drivertest.Gate{Entered: openEntered, Release: openRelease})

	resErr, ok := askActor(t.Context(), f.h, func() error {
		return f.h.resumeQueue(func() error { return f.s.index.CheckTail(t.Context(), f.h.logicalID) })
	})
	require.That(t, ok && resErr == nil, ok, resErr)
	select {
	case <-openEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("replacement Open did not start")
	}

	// Cancel q1 while Open is still blocked.
	cancelRes, ok := askActor(t.Context(), f.h, func() (out struct {
		epoch uint64
		st    any
		err   error
	}) {
		out.epoch = f.h.routes.epoch
		out.st, out.err = f.h.cancelRoute("q1")
		return out
	})
	require.That(t, ok && cancelRes.err == nil && cancelRes.st.(proto.OperationStatus).State == "cancelled", ok, cancelRes)

	// Force close while r.opening != "" must return busy (never falsely succeed).
	closePeer := &peer{s: f.s, ctx: f.s.ctx, cancel: func() {}, out: make(chan outgoing, 8)}
	epoch := cancelRes.epoch
	closeParams := marshal(proto.SessionCloseParams{Session: f.h.id, Force: true, BindingEpoch: &epoch})
	_, ok = askActor(t.Context(), f.h, func() bool {
		f.h.routeRequestReady(closePeer, sessionCall{
			Frame: proto.Frame{ID: 135, Method: proto.MethodSessionClose, Params: closeParams},
			ref:   proto.SessionRef{Session: f.h.id, BindingEpoch: &epoch},
		})
		return true
	})
	require.That(t, ok)
	select {
	case msg := <-closePeer.out:
		var fr proto.Frame
		require.NoError(t, decode(msg.data, &fr))
		require.That(t, fr.Error != nil && fr.Error.Code == proto.CodeBusy, "force close succeeded while writer opening:", fr)
	case <-time.After(3 * time.Second):
		t.Fatal("force close during open did not reply")
	}

	// Release Open -> writer #2 attaches cleanly, then a subsequent force close releases it for real.
	f.d.setOpenGate(drivertest.Gate{})
	unblock()
	waitQueueCondition(t, f.h, "writer #2 attached", func() bool {
		return f.h.routes.writer != nil && f.h.routes.opening == "" && f.h.routes.epoch == epoch
	})

	_, ok = askActor(t.Context(), f.h, func() bool {
		f.h.routeRequestReady(closePeer, sessionCall{
			Frame: proto.Frame{ID: 136, Method: proto.MethodSessionClose, Params: closeParams},
			ref:   proto.SessionRef{Session: f.h.id, BindingEpoch: &epoch},
		})
		return true
	})
	require.That(t, ok)
	select {
	case msg := <-closePeer.out:
		var fr proto.Frame
		require.NoError(t, decode(msg.data, &fr))
		require.That(t, fr.Error == nil, "force close after attach failed:", fr)
	case <-time.After(3 * time.Second):
		t.Fatal("force close after attach did not reply")
	}

	waitQueueCondition(t, f.h, "writer #2 closed cleanly", func() bool {
		return f.h.routes.writer == nil && f.h.phase == proto.PhaseCold
	})
	require.That(t, f.d.Counts().Writers == 0 && f.d.Counts().NativeSends == 1 && f.s.queueMemory.Load() == 0,
		f.d.Counts(), f.s.queueMemory.Load())
}

// B14: Preflight probe ownership must be registered synchronously on the actor
// BEFORE launching background CatalogContext / LiveModels work, and already-cancelled
// preflight contexts must never acquire model probe slots or invoke LiveModels.
func TestUnifiedQueuePreflightProbesRegisteredBeforeCatalogContext(t *testing.T) {
	f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{}, driver.Capabilities{SetThinking: true}, nil, nil)
	v1 := uint64(1)
	st, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "run", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
	})
	require.NoError(t, err)
	require.That(t, st.State == "accepted", st)

	catEntered := make(chan struct{}, 16)
	catRelease := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(catRelease) }) }
	t.Cleanup(unblock)

	var catCalls atomic.Int32
	var cancelledLiveCalls atomic.Int32
	f.d.setCatalogCtxFn(func(ctx context.Context, _ driver.Model) context.Context {
		if catCalls.Add(1) == 1 {
			catEntered <- struct{}{}
			<-catRelease
		}
		return ctx
	})
	f.d.setLiveModelsFn(func(ctx context.Context, display *driver.ModelList) ([]driver.RouteModel, error) {
		if ctx.Err() != nil {
			cancelledLiveCalls.Add(1)
		}
		return f.d.Fake.RouteModels(context.Background(), f.cwd)
	})

	for i := 1; i <= 8; i++ {
		id := "q" + strconv.Itoa(i)
		q, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: id, RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: id,
		})
		require.NoError(t, err)
		require.That(t, q.State == "queued", id, q)
	}

	f.settleTurn(t, "run")
	select {
	case <-catEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("q1 did not enter CatalogContext")
	}

	// Cancel q1..q8 while q1 is still blocked in CatalogContext (before BeginModelProbe),
	// then enqueue q9. Because probe ownership was registered synchronously on the actor,
	// no additional workers are launched for q2..q9.
	for i := 1; i <= 8; i++ {
		id := "q" + strconv.Itoa(i)
		cancelRes, ok := askActor(t.Context(), f.h, func() (out struct {
			st  any
			err error
		}) {
			out.st, out.err = f.h.cancelRoute(id)
			return out
		})
		require.That(t, ok && cancelRes.err == nil && cancelRes.st.(proto.OperationStatus).State == "cancelled", id, ok, cancelRes)
	}
	q9, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "q9", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "after-catalog-ctx-cancels",
	})
	require.NoError(t, err)
	require.That(t, q9.State == "queued", q9)

	require.That(t, catCalls.Load() == 1 && f.h.routes.preflightProbes.Load() == 1,
		catCalls.Load(), f.h.routes.preflightProbes.Load())

	// An unrelated client's model lookup succeeds immediately.
	dir, err := f.s.catalogFor(t.Context(), f.cwd, "", nil, "worker")
	require.NoError(t, err)
	require.That(t, len(dir.rows) == 3, dir.rows)

	// Releasing q1's CatalogContext must NOT call LiveModels with a cancelled ctx,
	// must free the preflight registration, and must automatically dispatch q9.
	unblock()
	f.settleTurn(t, "q9")

	require.That(t, cancelledLiveCalls.Load() == 0, "cancelled context reached LiveModels:", cancelledLiveCalls.Load())
	require.That(t, f.h.routes.preflightProbes.Load() == 0 && f.s.queueMemory.Load() == 0,
		f.h.routes.preflightProbes.Load(), f.s.queueMemory.Load())
	var ids []string
	for _, in := range f.d.Dispatches() {
		ids = append(ids, in.OperationID)
	}
	require.That(t, slices.Equal(ids, []string{"run", "q9"}), ids)
}

// B15: Abort racing with recoverable Open failures (DeadlineExceeded, ErrClosed,
// context.Canceled) or LiveModels returning context.Canceled must preserve the
// undispatched queued head in the paused queue, while identity loss fails closed.
func TestUnifiedQueueAbortBeforeWritePreservesHeadAcrossErrors(t *testing.T) {
	openCases := []struct {
		name      string
		err       error
		preserved bool
	}{
		{name: "open_deadline_exceeded", err: context.DeadlineExceeded, preserved: true},
		{name: "open_err_closed", err: driver.ErrClosed, preserved: true},
		{name: "open_context_canceled", err: context.Canceled, preserved: true},
		{name: "open_identity_loss_fail_closed", err: driver.ErrHistory, preserved: false},
	}
	for _, tc := range openCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{EOF: driver.ReleaseOnEOF}, driver.Capabilities{SetThinking: true}, nil, nil)
			v1 := uint64(1)
			st, err := f.submitAs(t, f.p1, proto.SubmitParams{
				OperationID: "run", RouteID: f.routes["model-a"].RouteID,
				ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
			})
			require.NoError(t, err)
			require.That(t, st.State == "accepted", st)

			_, ok := askActor(t.Context(), f.h, func() bool {
				f.h.routes.paused = true
				return true
			})
			require.That(t, ok)

			q1, err := f.submitAs(t, f.p1, proto.SubmitParams{
				OperationID: "q1", RouteID: f.routes["model-a"].RouteID,
				ExpectedSelectionVersion: &v1, Intent: "next", Text: "abort-during-open",
			})
			require.NoError(t, err)
			require.That(t, q1.State == "queued", q1)

			f.settleTurn(t, "run")
			require.NoError(t, f.d.latestBinding().Close())
			waitQueueCondition(t, f.h, "writer #1 closed", func() bool {
				return f.h.routes.writer == nil && f.h.routes.paused && !f.h.routes.closing()
			})

			openEntered := make(chan struct{}, 2)
			openRelease := make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(openRelease) }) }
			t.Cleanup(unblock)
			f.d.setOpenGate(drivertest.Gate{Entered: openEntered, Release: openRelease, Err: tc.err})

			resErr, ok := askActor(t.Context(), f.h, func() error {
				return f.h.resumeQueue(func() error { return f.s.index.CheckTail(t.Context(), f.h.logicalID) })
			})
			require.That(t, ok && resErr == nil, ok, resErr)
			select {
			case <-openEntered:
			case <-time.After(3 * time.Second):
				t.Fatal("replacement Open did not start")
			}

			// Abort sets paused before Open returns its error.
			abortPeer := &peer{s: f.s, ctx: f.s.ctx, cancel: func() {}, out: make(chan outgoing, 4)}
			_, ok = askActor(t.Context(), f.h, func() bool {
				f.h.routeRequestReady(abortPeer, sessionCall{Frame: proto.Frame{ID: 1, Method: proto.MethodSessionAbort}})
				return true
			})
			require.That(t, ok)
			f.d.setOpenGate(drivertest.Gate{})
			unblock()

			if tc.preserved {
				waitQueueCondition(t, f.h, "q1 preserved paused after Open error", func() bool {
					return f.h.routes.paused && f.h.routes.sending == nil && f.h.routes.opening == "" &&
						f.h.routes.queue.len() == 1 && f.h.routes.queue.head().op.ID == "q1"
				})
				op, err := f.s.index.Operation(t.Context(), "q1")
				require.NoError(t, err)
				require.That(t, op.State == "queued" && op.Reason == "", op)
				require.That(t, f.d.Counts().NativeSends == 1, f.d.Counts())

				// Explicit resume opens a fresh writer and dispatches q1 once.
				resErr, ok = askActor(t.Context(), f.h, func() error {
					return f.h.resumeQueue(func() error { return f.s.index.CheckTail(t.Context(), f.h.logicalID) })
				})
				require.That(t, ok && resErr == nil, ok, resErr)
				f.settleTurn(t, "q1")
				require.That(t, f.d.Counts().NativeSends == 2 && f.s.queueMemory.Load() == 0, f.d.Counts(), f.s.queueMemory.Load())
			} else {
				waitQueueCondition(t, f.h, "q1 failed closed on Open identity loss", func() bool {
					return f.h.routes.sending == nil && f.h.routes.opening == "" && f.h.routes.queue.len() == 0
				})
				op, err := f.s.index.Operation(t.Context(), "q1")
				require.NoError(t, err)
				require.That(t, op.State == "failed" && op.Reason == "writer_unavailable", op)
				require.That(t, f.d.Counts().NativeSends == 1 && f.s.queueMemory.Load() == 0, f.d.Counts(), f.s.queueMemory.Load())
			}
		})
	}

	t.Run("live_models_context_canceled", func(t *testing.T) {
		f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{}, driver.Capabilities{SetThinking: true}, nil, nil)
		v1 := uint64(1)
		st, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: "run", RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
		})
		require.NoError(t, err)
		require.That(t, st.State == "accepted", st)

		q1, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: "q1", RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: "abort-during-live-canceled",
		})
		require.NoError(t, err)
		require.That(t, q1.State == "queued", q1)

		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(unblock)
		var first atomic.Bool
		first.Store(true)
		f.d.setLiveModelsFn(func(ctx context.Context, display *driver.ModelList) ([]driver.RouteModel, error) {
			if first.CompareAndSwap(true, false) {
				entered <- struct{}{}
				<-release
				return nil, context.Canceled
			}
			return f.d.Fake.RouteModels(ctx, f.cwd)
		})

		f.settleTurn(t, "run")
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("q1 did not enter LiveModels")
		}

		abortPeer := &peer{s: f.s, ctx: f.s.ctx, cancel: func() {}, out: make(chan outgoing, 4)}
		_, ok := askActor(t.Context(), f.h, func() bool {
			f.h.routeRequestReady(abortPeer, sessionCall{Frame: proto.Frame{ID: 1, Method: proto.MethodSessionAbort}})
			return true
		})
		require.That(t, ok)
		unblock()

		waitQueueCondition(t, f.h, "q1 preserved paused after LiveModels context.Canceled", func() bool {
			return f.h.routes.paused && f.h.routes.sending == nil && f.h.routes.queue.len() == 1 && f.h.routes.queue.head().op.ID == "q1"
		})
		op, err := f.s.index.Operation(t.Context(), "q1")
		require.NoError(t, err)
		require.That(t, op.State == "queued" && op.Reason == "", op)
		require.That(t, f.d.Counts().NativeSends == 1, f.d.Counts())

		resErr, ok := askActor(t.Context(), f.h, func() error {
			return f.h.resumeQueue(func() error { return f.s.index.CheckTail(t.Context(), f.h.logicalID) })
		})
		require.That(t, ok && resErr == nil, ok, resErr)
		f.settleTurn(t, "q1")
		require.That(t, f.d.Counts().NativeSends == 2 && f.s.queueMemory.Load() == 0, f.d.Counts(), f.s.queueMemory.Load())
	})
}

// failingAdvanceLedger injects either an uncommitted write failure or a
// commit-lost write failure (commit succeeds in SQLite, error returned) on
// AdvanceOperation for a specific operation ID and target state.
type failingAdvanceLedger struct {
	routeLedger
	id         string
	to         string
	commitLost bool
	remaining  atomic.Int32 // <0 fails indefinitely; >0 fails that many times
	attempts   atomic.Int32
}

func (l *failingAdvanceLedger) AdvanceOperation(ctx context.Context, id, from, to, receipt, reason string) (catalog.Operation, error) {
	if id == l.id && to == l.to {
		l.attempts.Add(1)
		rem := l.remaining.Load()
		if rem < 0 || (rem > 0 && l.remaining.CompareAndSwap(rem, rem-1)) {
			if l.commitLost {
				_, _ = l.routeLedger.AdvanceOperation(ctx, id, from, to, receipt, reason)
			}
			return catalog.Operation{}, errors.New("injected advance failure")
		}
	}
	return l.routeLedger.AdvanceOperation(ctx, id, from, to, receipt, reason)
}

// B16: When an undispatched input (registered, before send_attempting) is
// interrupted during preflight (CheckNext or LiveModels) and the ledger write
// fails (uncommitted or commit-lost) or keeps failing, interruptRouteOperations
// must take explicit terminal-persistence ownership via writeTerminal/terminalDebt
// rather than leaving r.sending wedged after endPreflight() invalidates the old
// callback.
func TestUnifiedQueueInterruptPreflightLedgerFailureRecovery(t *testing.T) {
	cases := []struct {
		name         string
		stage        string // "check_next" or "live_models"
		faultCount   int32  // 0 = normal control, 1 = once, -1 = persistent until reset
		commitLost   bool
		expectFenced bool
	}{
		{name: "normal_interrupt_control", stage: "check_next", faultCount: 0},
		{name: "check_next_write_uncommitted", stage: "check_next", faultCount: 1, commitLost: false},
		{name: "check_next_commit_lost", stage: "check_next", faultCount: 1, commitLost: true},
		{name: "live_models_write_uncommitted", stage: "live_models", faultCount: 1, commitLost: false},
		{name: "live_models_commit_lost", stage: "live_models", faultCount: 1, commitLost: true},
		{name: "persistent_write_failure_keeps_fence", stage: "check_next", faultCount: -1, commitLost: false, expectFenced: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entered := make(chan struct{}, 1)
			exited := make(chan struct{})
			var exitedOnce sync.Once
			markExited := func() { exitedOnce.Do(func() { close(exited) }) }

			var checkNext func(context.Context) error
			policy := driver.ExecutionPolicy{}
			if tc.stage == "check_next" {
				policy.DeferNextSelection = true
				var first atomic.Bool
				first.Store(true)
				checkNext = func(ctx context.Context) error {
					if first.CompareAndSwap(true, false) {
						defer markExited()
						entered <- struct{}{}
						<-ctx.Done()
						return ctx.Err()
					}
					return nil
				}
			}

			f := newUnifiedQueueFixture(t, policy, driver.Capabilities{SetThinking: true}, checkNext, nil)
			if tc.stage == "live_models" {
				var first atomic.Bool
				first.Store(true)
				f.d.setLiveModelsFn(func(ctx context.Context, display *driver.ModelList) ([]driver.RouteModel, error) {
					if first.CompareAndSwap(true, false) {
						defer markExited()
						entered <- struct{}{}
						<-ctx.Done()
						return nil, ctx.Err()
					}
					return f.d.Fake.RouteModels(ctx, f.cwd)
				})
			}

			// Submit a direct (registered, non-queued) ordinary next input "first".
			v1 := uint64(1)
			var replyCount atomic.Int32
			replyCh := make(chan struct {
				st  proto.OperationStatus
				err error
			}, 4)
			firstParams := proto.SubmitParams{
				OperationID: "first", RouteID: f.routes["model-a"].RouteID,
				ExpectedSelectionVersion: &v1, Intent: "next", Text: "interrupted-preflight",
			}
			require.That(t, f.h.post(func() {
				if err := f.h.submitInput(f.p1, sessionCall{submit: &firstParams}, func(a any, err error) {
					replyCount.Add(1)
					var st proto.OperationStatus
					if a != nil {
						st = a.(proto.OperationStatus)
					}
					replyCh <- struct {
						st  proto.OperationStatus
						err error
					}{st, err}
				}); err != nil {
					replyCount.Add(1)
					replyCh <- struct {
						st  proto.OperationStatus
						err error
					}{err: err}
				}
			}))

			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatalf("first did not enter %s", tc.stage)
			}

			var fault *failingAdvanceLedger
			if tc.faultCount != 0 {
				fault = &failingAdvanceLedger{
					routeLedger: f.ledger.base,
					id:          "first",
					to:          "failed",
					commitLost:  tc.commitLost,
				}
				fault.remaining.Store(tc.faultCount)
				f.ledger.set(fault)
			}

			// Inject non-terminal BindingError while first is blocked in preflight.
			f.d.Emit(f.d.latestBinding(), driver.Event{Kind: driver.BindingError, Text: "transient transport error"})

			// Preflight worker must observe context cancellation and exit cleanly.
			select {
			case <-exited:
			case <-time.After(3 * time.Second):
				t.Fatalf("%s preflight worker did not exit on interrupt", tc.stage)
			}

			// First submit must receive exactly one reply.
			select {
			case rep := <-replyCh:
				if tc.faultCount == 0 || tc.commitLost {
					require.That(t, rep.err == nil && rep.st.State == "failed" && rep.st.Reason == "writer_closed", rep)
				} else {
					require.That(t, rep.err != nil, "expected error reply on uncommitted write failure", rep)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("first submit never received a reply")
			}

			// In ALL cases, r.sending must be released immediately (never wedged),
			// queue memory must be 0, and NativeSends must be 0.
			snap, ok := askActor(t.Context(), f.h, func() (out struct {
				sendingNil bool
				hasDebt    bool
				probes     int32
				queueBytes int64
			}) {
				out.sendingNil = f.h.routes.sending == nil
				out.hasDebt = f.h.routes.terminalDebt != nil
				out.probes = f.h.routes.preflightProbes.Load()
				out.queueBytes = f.h.routes.queue.bytes
				return out
			})
			require.That(t, ok && snap.sendingNil && snap.queueBytes == 0 && f.s.queueMemory.Load() == 0 && f.d.Counts().NativeSends == 0,
				snap, f.s.queueMemory.Load(), f.d.Counts())

			if tc.faultCount == 0 || tc.commitLost {
				// Terminal state already durable -> no debt needed.
				require.That(t, !snap.hasDebt, "unexpected terminalDebt after confirmed terminal state", snap)
				op, err := f.s.index.Operation(t.Context(), "first")
				require.NoError(t, err)
				require.That(t, op.State == "failed" && op.Reason == "writer_closed", op)
			} else {
				// Uncommitted write failure -> explicit terminalDebt MUST fence unsafe sends.
				require.That(t, snap.hasDebt, "missing terminalDebt after uncommitted interrupt write failure")
				_, err := f.submitAs(t, f.p1, proto.SubmitParams{
					OperationID: "blocked-during-debt", RouteID: f.routes["model-a"].RouteID,
					ExpectedSelectionVersion: &v1, Intent: "next", Text: "must-be-fenced",
				})
				require.That(t, errors.Is(err, catalog.ErrUnresolved), "expected unresolved fence during debt:", err)
				require.That(t, f.d.Counts().NativeSends == 0, f.d.Counts())

				if tc.expectFenced {
					// Trigger retry while fault is STILL active -> debt & fence stay intact, zero native sends.
					stillFenced, ok := askActor(t.Context(), f.h, func() bool {
						f.h.retryTerminal()
						return f.h.routes.terminalDebt != nil && f.h.routes.sending == nil
					})
					require.That(t, ok && stillFenced, "persistent failure dropped terminalDebt fence")
					require.That(t, fault.attempts.Load() >= 2 && f.d.Counts().NativeSends == 0, fault.attempts.Load(), f.d.Counts())
					f.ledger.reset()
				}

				// Now trigger terminal retry with healthy ledger -> persists failed/writer_closed and clears debt.
				cleared, ok := askActor(t.Context(), f.h, func() bool {
					f.h.retryTerminal()
					return f.h.routes.terminalDebt == nil && f.h.routes.sending == nil
				})
				require.That(t, ok && cleared, "retryTerminal did not clear debt after ledger recovered")
				op, err := f.s.index.Operation(t.Context(), "first")
				require.NoError(t, err)
				require.That(t, op.State == "failed" && op.Reason == "writer_closed", op)
			}

			// Wait until any exiting probe releases preflightProbes cleanly.
			waitQueueCondition(t, f.h, "preflightProbes drained", func() bool {
				return f.h.routes.preflightProbes.Load() == 0
			})

			// Session MUST be fully recoverable: submit a new message, settle it, and close cleanly.
			st2, err := f.submitAs(t, f.p1, proto.SubmitParams{
				OperationID: "second", RouteID: f.routes["model-a"].RouteID,
				ExpectedSelectionVersion: &v1, Intent: "next", Text: "session-recovered",
			})
			require.NoError(t, err)
			require.That(t, st2.State == "accepted", st2)
			f.settleTurn(t, "second")
			waitQueueCondition(t, f.h, "actor idle after second turn", func() bool {
				return len(f.h.routes.turns) == 0 && f.h.routes.settle == nil && f.h.routes.sending == nil
			})

			closePeer := &peer{s: f.s, ctx: f.s.ctx, cancel: func() {}, out: make(chan outgoing, 8)}
			epoch := uint64(1)
			closeParams := marshal(proto.SessionCloseParams{Session: f.h.id, Force: true, BindingEpoch: &epoch})
			require.That(t, f.h.post(func() {
				f.h.routeRequestReady(closePeer, sessionCall{
					Frame: proto.Frame{ID: 200, Method: proto.MethodSessionClose, Params: closeParams},
					ref:   proto.SessionRef{Session: f.h.id, BindingEpoch: &epoch},
				})
			}))
			select {
			case msg := <-closePeer.out:
				var fr proto.Frame
				require.NoError(t, decode(msg.data, &fr))
				require.That(t, fr.Error == nil, "session close failed after recovery:", fr)
			case <-time.After(3 * time.Second):
				t.Fatal("session close timed out after recovery")
			}
			waitQueueCondition(t, f.h, "writer closed cleanly after recovery", func() bool {
				return f.h.routes.writer == nil && f.h.phase == proto.PhaseCold
			})
			require.That(t, f.d.Counts().Writers == 0, f.d.Counts())

			require.That(t, replyCount.Load() == 1, "first submit received unexpected reply count:", replyCount.Load())
			require.That(t, f.d.Counts().NativeSends == 1 && f.s.queueMemory.Load() == 0, f.d.Counts(), f.s.queueMemory.Load())
		})
	}
}

// B17: When LiveModels returns a composite error containing both writer identity
// loss (driver.ErrHistory) and context.DeadlineExceeded, identity loss MUST take
// precedence over timeout so the compromised writer fails closed instead of
// requeuing and reusing the same writer.
func TestUnifiedQueueAbortLiveModelsIdentityPriority(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		preserved bool
	}{
		{name: "err_history", err: driver.ErrHistory, preserved: false},
		{name: "err_history_and_closed", err: errors.Join(driver.ErrHistory, driver.ErrClosed), preserved: false},
		{name: "deadline_exceeded", err: context.DeadlineExceeded, preserved: true},
		{name: "err_history_and_deadline_exceeded", err: errors.Join(driver.ErrHistory, context.DeadlineExceeded), preserved: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{EOF: driver.ReleaseOnEOF}, driver.Capabilities{SetThinking: true}, nil, nil)
			v1 := uint64(1)
			st, err := f.submitAs(t, f.p1, proto.SubmitParams{
				OperationID: "run", RouteID: f.routes["model-a"].RouteID,
				ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
			})
			require.NoError(t, err)
			require.That(t, st.State == "accepted", st)

			q1, err := f.submitAs(t, f.p1, proto.SubmitParams{
				OperationID: "q1", RouteID: f.routes["model-a"].RouteID,
				ExpectedSelectionVersion: &v1, Intent: "next", Text: "identity-vs-timeout",
			})
			require.NoError(t, err)
			require.That(t, q1.State == "queued", q1)

			entered := make(chan struct{}, 1)
			release := make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			t.Cleanup(unblock)
			var first atomic.Bool
			first.Store(true)
			f.d.setLiveModelsFn(func(ctx context.Context, display *driver.ModelList) ([]driver.RouteModel, error) {
				if first.CompareAndSwap(true, false) {
					entered <- struct{}{}
					<-release
					return nil, tc.err
				}
				return f.d.Fake.RouteModels(ctx, f.cwd)
			})

			f.settleTurn(t, "run")
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("q1 did not enter LiveModels")
			}

			abortPeer := &peer{s: f.s, ctx: f.s.ctx, cancel: func() {}, out: make(chan outgoing, 4)}
			_, ok := askActor(t.Context(), f.h, func() bool {
				f.h.routeRequestReady(abortPeer, sessionCall{Frame: proto.Frame{ID: 1, Method: proto.MethodSessionAbort}})
				return true
			})
			require.That(t, ok)
			unblock()

			if tc.preserved {
				waitQueueCondition(t, f.h, "q1 preserved paused on pure deadline", func() bool {
					return f.h.routes.paused && f.h.routes.sending == nil && f.h.routes.queue.len() == 1 && f.h.routes.queue.head().op.ID == "q1"
				})
				op, err := f.s.index.Operation(t.Context(), "q1")
				require.NoError(t, err)
				require.That(t, op.State == "queued" && op.Reason == "", op)
				resErr, ok := askActor(t.Context(), f.h, func() error {
					return f.h.resumeQueue(func() error { return f.s.index.CheckTail(t.Context(), f.h.logicalID) })
				})
				require.That(t, ok && resErr == nil, ok, resErr)
				f.settleTurn(t, "q1")
				require.That(t, f.d.Counts().NativeSends == 2 && f.s.queueMemory.Load() == 0, f.d.Counts(), f.s.queueMemory.Load())
			} else {
				waitQueueCondition(t, f.h, "q1 failed closed and identity-lost writer detached", func() bool {
					return f.h.routes.sending == nil && f.h.routes.queue.len() == 0 && f.h.routes.writer == nil
				})
				op, err := f.s.index.Operation(t.Context(), "q1")
				require.NoError(t, err)
				require.That(t, op.State == "failed" && f.d.Counts().NativeSends == 1 && f.s.queueMemory.Load() == 0, op, f.d.Counts(), f.s.queueMemory.Load())
			}
		})
	}
}
