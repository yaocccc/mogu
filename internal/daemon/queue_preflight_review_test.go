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
		member, err := idx.CurrentMember(ctx, row.ID)
		require.NoError(t, err)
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
