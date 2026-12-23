package daemon

import (
	"context"
	"errors"
	"path/filepath"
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

type selectionTimingDriver struct {
	*drivertest.Fake
	policy    driver.ExecutionPolicy
	openErr   atomic.Pointer[error]
	liveMu    sync.Mutex
	liveGate  drivertest.Gate
	raw       driver.Binding
	checkNext func(context.Context) error
}

func (d *selectionTimingDriver) ExecutionPolicy() driver.ExecutionPolicy { return d.policy }

func (d *selectionTimingDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	if ep := d.openErr.Load(); ep != nil && *ep != nil {
		return nil, *ep
	}
	b, err := d.Fake.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	d.liveMu.Lock()
	d.raw = b
	d.liveMu.Unlock()
	if d.checkNext != nil {
		return &selectionTimingCheckBinding{
			selectionTimingBinding: selectionTimingBinding{Binding: b, live: b.(driver.LiveCatalog), d: d},
		}, nil
	}
	return &selectionTimingBinding{Binding: b, live: b.(driver.LiveCatalog), d: d}, nil
}

func (d *selectionTimingDriver) currentBinding() driver.Binding {
	d.liveMu.Lock()
	defer d.liveMu.Unlock()
	return d.raw
}

type selectionTimingBinding struct {
	driver.Binding
	live driver.LiveCatalog
	d    *selectionTimingDriver
}

func (b *selectionTimingBinding) LiveModels(ctx context.Context, display *driver.ModelList) ([]driver.RouteModel, error) {
	b.d.liveMu.Lock()
	g := b.d.liveGate
	b.d.liveMu.Unlock()
	if g.Entered != nil {
		select {
		case g.Entered <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if g.Release != nil {
		select {
		case <-g.Release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if g.Err != nil {
		return nil, g.Err
	}
	return b.live.LiveModels(ctx, display)
}

type selectionTimingCheckBinding struct {
	selectionTimingBinding
}

func (b *selectionTimingCheckBinding) CheckNext(ctx context.Context) error {
	return b.d.checkNext(ctx)
}

type selectionTimingFixture struct {
	s       *Server
	h       *handle
	p       *peer
	d       *selectionTimingDriver
	dbPath  string
	cwd     string
	key     driver.NativeKey
	routes  map[string]proto.ModelRoute
	version uint64
}

func newSelectionTimingFixture(t *testing.T, policy driver.ExecutionPolicy, startLive bool, checkNext func(context.Context) error) *selectionTimingFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cwd := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "index.sqlite")
	models := []driver.RouteModel{
		{Model: driver.Model{Provider: "prov", ID: "model-a"}, Thinking: []string{"low", "medium", "high"}},
		{Model: driver.Model{Provider: "prov", ID: "model-b"}, Thinking: []string{"low", "medium", "high"}},
		{Model: driver.Model{Provider: "prov", ID: "model-c"}, Thinking: []string{"low", "medium", "high"}},
	}
	fake := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "scope", RouteModels: models})
	key := fake.Seed("sess-1", cwd, "", nil)
	drv := &selectionTimingDriver{Fake: fake, policy: policy, checkNext: checkNext}
	reg, err := driver.NewRegistry(driver.Instance{
		ID: "worker", Kind: "fake", Driver: drv, Health: driver.Ready,
		Capabilities: driver.Capabilities{SetThinking: true},
	})
	require.NoError(t, err)
	idx, err := catalog.Open(dbPath, backend.IndexFormat())
	require.NoError(t, err)
	s := &Server{
		ctx: ctx, cancel: cancel, backends: reg, index: idx, ledger: idx,
		scanner: catalog.NewScanner(reg, idx, nil),
		handles: map[string]*handle{}, files: map[string]*handle{}, byLogical: map[string]*handle{},
		opening: map[string]chan struct{}{}, peers: map[*peer]bool{},
		cfg: Config{ColdGrace: time.Hour},
	}
	t.Cleanup(func() {
		cancel()
		s.wg.Wait()
		_ = idx.Close()
	})
	row, _, err := idx.Observe(ctx, "worker", driver.Metadata{Key: key, CWD: cwd})
	require.NoError(t, err)
	m, err := idx.CurrentMember(ctx, row.ID)
	require.NoError(t, err)
	dir, err := s.catalogFor(ctx, cwd, "", nil, "worker")
	require.NoError(t, err)
	byModel := make(map[string]proto.ModelRoute, len(dir.rows))
	for _, r := range dir.rows {
		byModel[r.Model] = r
	}
	require.That(t, len(byModel) == 3, byModel)
	row, err = idx.SelectRoute(ctx, row.ID, byModel["model-a"].RouteID, "low", 0)
	require.NoError(t, err)
	require.That(t, row.SelectionVersion == 1, row.SelectionVersion)

	h := newHandle(s, "", cwd)
	h.logicalID, h.source, h.availability = row.ID, "worker", "available"
	h.nativeRef = m
	h.state.ID = key.ID
	h.setSelection(row)
	h.routes.catalog = dir.rows
	h.routes.presentation.read = evidenceCurrent
	h.routes.presentation.verdict = evidenceAllowed
	if startLive {
		w, err := h.routes.controller.Open(ctx, reg, "worker", driver.OpenRequest{Epoch: 1, CWD: cwd, Resume: &key})
		require.NoError(t, err)
		h.routes.writer, h.routes.writerInstance, h.routes.epoch = w, "worker", 1
		h.phase = proto.PhaseLive
		h.watchRoute(w)
	}
	require.NoError(t, s.startHandle(h))
	p := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 32)}
	return &selectionTimingFixture{
		s: s, h: h, p: p, d: drv, dbPath: dbPath, cwd: cwd, key: key,
		routes: byModel, version: row.SelectionVersion,
	}
}

func (f *selectionTimingFixture) submit(t *testing.T, v proto.SubmitParams) (<-chan proto.OperationStatus, <-chan error) {
	t.Helper()
	statusCh := make(chan proto.OperationStatus, 1)
	errCh := make(chan error, 1)
	ok := f.h.post(func() {
		err := f.h.submitInput(f.p, sessionCall{submit: &v}, func(res any, err error) {
			if err != nil {
				errCh <- err
				return
			}
			statusCh <- res.(proto.OperationStatus)
		})
		if err != nil {
			errCh <- err
		}
	})
	require.That(t, ok, "actor rejected submit")
	return statusCh, errCh
}

func (f *selectionTimingFixture) waitReply(t *testing.T, statusCh <-chan proto.OperationStatus, errCh <-chan error) (proto.OperationStatus, error) {
	t.Helper()
	select {
	case st := <-statusCh:
		return st, nil
	case err := <-errCh:
		return proto.OperationStatus{}, err
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for submit reply")
		return proto.OperationStatus{}, nil
	}
}

func (f *selectionTimingFixture) actorState(t *testing.T) (selected, thinking string, version uint64, queued int) {
	t.Helper()
	_, ok := askActor(t.Context(), f.h, func() bool {
		selected, thinking, version, queued = f.h.routes.selected, f.h.routes.thinking, f.h.routes.version, f.h.routes.queue.len()
		return true
	})
	require.That(t, ok, "actor unavailable")
	return
}

func (f *selectionTimingFixture) persistedAfterRestart(t *testing.T) catalog.Logical {
	t.Helper()
	f.s.cancel()
	f.s.wg.Wait()
	require.NoError(t, f.s.index.Close())
	reopened, err := catalog.Open(f.dbPath, backend.IndexFormat())
	require.NoError(t, err)
	t.Cleanup(func() { _ = reopened.Close() })
	row, err := reopened.Get(t.Context(), f.h.logicalID)
	require.NoError(t, err)
	return row
}

// R1: Non-deferred writers publish localRoute selection before async live
// model validation, so a stale shared submission cannot slip in and execute.
func TestNonDeferredLocalRouteRejectsStaleSharedDuringLiveCatalog(t *testing.T) {
	f := newSelectionTimingFixture(t, driver.ExecutionPolicy{}, true, nil)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)

	f.d.liveMu.Lock()
	f.d.liveGate = drivertest.Gate{Entered: entered, Release: release}
	f.d.liveMu.Unlock()

	v1 := uint64(1)
	stB, errB := f.submit(t, proto.SubmitParams{
		OperationID:              "op-b",
		RouteID:                  f.routes["model-b"].RouteID,
		Thinking:                 "high",
		LocalRoute:               true,
		ExpectedSelectionVersion: &v1,
		Intent:                   "next",
		Text:                     "run on B",
	})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("live model query did not start")
	}

	// While B's live model check is paused, a stale client targeting model-a at
	// version 1 must be rejected with selection_conflict, never queued.
	stA, errA := f.submit(t, proto.SubmitParams{
		OperationID:              "op-stale-a",
		RouteID:                  f.routes["model-a"].RouteID,
		LocalRoute:               false,
		ExpectedSelectionVersion: &v1,
		Intent:                   "next",
		Text:                     "stale on A",
	})
	gotA, gotErrA := f.waitReply(t, stA, errA)
	require.That(t, errors.Is(gotErrA, catalog.ErrSelectionConflict), gotA, gotErrA)

	sel, think, ver, queued := f.actorState(t)
	require.That(t, sel == f.routes["model-b"].RouteID && think == "high" && ver == 2 && queued == 0, sel, think, ver, queued)

	unblock()
	gotB, gotErrB := f.waitReply(t, stB, errB)
	require.NoError(t, gotErrB)
	require.That(t, gotB.State == "accepted", gotB)

	dispatches := f.d.Dispatches()
	require.That(t, len(dispatches) == 1 && dispatches[0].OperationID == "op-b" &&
		dispatches[0].Model == "model-b" && dispatches[0].Thinking == "high", dispatches)
}

// R2: An earlier localRoute submission whose live model query is delayed must
// not overwrite a newer acknowledged explicit session.selectRoute.
func TestNonDeferredLocalRouteDoesNotOverwriteLaterSelectRoute(t *testing.T) {
	f := newSelectionTimingFixture(t, driver.ExecutionPolicy{}, true, nil)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)

	f.d.liveMu.Lock()
	f.d.liveGate = drivertest.Gate{Entered: entered, Release: release}
	f.d.liveMu.Unlock()

	v1 := uint64(1)
	stB, errB := f.submit(t, proto.SubmitParams{
		OperationID:              "op-b",
		RouteID:                  f.routes["model-b"].RouteID,
		Thinking:                 "high",
		LocalRoute:               true,
		ExpectedSelectionVersion: &v1,
		Intent:                   "next",
		Text:                     "run on B",
	})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("live model query did not start")
	}

	// B already published version 2 before entering LiveModels. Another client
	// now explicitly selects C/medium on version 2 -> version 3.
	v2 := uint64(2)
	res, ok := askActor(t.Context(), f.h, func() struct {
		res any
		err error
	} {
		r, e := f.h.selectRoute(f.p, proto.SelectRouteParams{
			RouteID:                  f.routes["model-c"].RouteID,
			Thinking:                 "medium",
			ExpectedSelectionVersion: &v2,
		})
		return struct {
			res any
			err error
		}{r, e}
	})
	require.That(t, ok && res.err == nil, ok, res.err)
	require.That(t, res.res.(proto.SelectionResult).SelectionVersion == 3, res.res)

	unblock()
	gotB, gotErrB := f.waitReply(t, stB, errB)
	require.NoError(t, gotErrB)
	require.That(t, gotB.State == "accepted", gotB)

	// Current turn executed frozen B/high, while shared selection remains C/medium v3.
	dispatches := f.d.Dispatches()
	require.That(t, len(dispatches) == 1 && dispatches[0].OperationID == "op-b" &&
		dispatches[0].Model == "model-b" && dispatches[0].Thinking == "high", dispatches)
	sel, think, ver, _ := f.actorState(t)
	require.That(t, sel == f.routes["model-c"].RouteID && think == "medium" && ver == 3, sel, think, ver)

	// Queue a follow-up shared submission at version 3 while B's turn is active,
	// then finish B's turn and verify C/medium dispatches next in strict order.
	f.d.liveMu.Lock()
	f.d.liveGate = drivertest.Gate{}
	f.d.liveMu.Unlock()
	turnB, ok := askActor(t.Context(), f.h, func() string {
		for id := range f.h.routes.turns {
			return id
		}
		return ""
	})
	require.That(t, ok && turnB != "", ok, turnB)
	acceptedC := make(chan struct{}, 1)
	f.d.Plan("op-c", drivertest.Script{AfterAccept: drivertest.Gate{Entered: acceptedC}})
	v3 := uint64(3)
	stC, errC := f.submit(t, proto.SubmitParams{
		OperationID:              "op-c",
		RouteID:                  f.routes["model-c"].RouteID,
		Thinking:                 "medium",
		LocalRoute:               false,
		ExpectedSelectionVersion: &v3,
		Intent:                   "next",
		Text:                     "follow up on C",
	})
	gotC, gotErrC := f.waitReply(t, stC, errC)
	require.NoError(t, gotErrC)
	require.That(t, gotC.State == "queued", gotC)
	require.NoError(t, f.d.Emit(f.d.currentBinding(), driver.Event{Kind: driver.TurnEnded, TurnID: turnB}))
	select {
	case <-acceptedC:
	case <-time.After(3 * time.Second):
		t.Fatal("follow-up submission on C was not dispatched after B ended")
	}

	dispatches = f.d.Dispatches()
	require.That(t, len(dispatches) == 2 &&
		dispatches[0].OperationID == "op-b" && dispatches[0].Model == "model-b" && dispatches[0].Thinking == "high" &&
		dispatches[1].OperationID == "op-c" && dispatches[1].Model == "model-c" && dispatches[1].Thinking == "medium", dispatches)

	// Persisted selection survives daemon restart intact.
	row := f.persistedAfterRestart(t)
	require.That(t, row.SelectedRoute == f.routes["model-c"].RouteID && row.Thinking == "medium" && row.SelectionVersion == 3, row)
}

// R3: Non-deferred writers persist the dispatched selection even when cold
// writer opening or live model directory lookup fails, and retain it across restart.
func TestNonDeferredSelectionPersistsOnOpenAndCatalogFailure(t *testing.T) {
	for _, tc := range []struct {
		name      string
		startLive bool
		reason    string
	}{
		{name: "open_failed", startLive: false, reason: "writer_unavailable"},
		{name: "live_catalog_failed", startLive: true, reason: "model_catalog_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSelectionTimingFixture(t, driver.ExecutionPolicy{}, tc.startLive, nil)
			if tc.startLive {
				f.d.liveMu.Lock()
				f.d.liveGate = drivertest.Gate{Err: errors.New("catalog unavailable")}
				f.d.liveMu.Unlock()
			} else {
				openFail := driver.ErrUnavailable
				f.d.openErr.Store(&openFail)
			}

			v1 := uint64(1)
			stB, errB := f.submit(t, proto.SubmitParams{
				OperationID:              "op-b",
				RouteID:                  f.routes["model-b"].RouteID,
				Thinking:                 "high",
				LocalRoute:               true,
				ExpectedSelectionVersion: &v1,
				Intent:                   "next",
				Text:                     "fail on B",
			})
			gotB, gotErrB := f.waitReply(t, stB, errB)
			require.NoError(t, gotErrB)
			require.That(t, gotB.State == "failed" && gotB.Reason == tc.reason, gotB)
			require.That(t, len(f.d.Dispatches()) == 0, f.d.Dispatches())

			sel, think, ver, _ := f.actorState(t)
			require.That(t, sel == f.routes["model-b"].RouteID && think == "high" && ver == 2, sel, think, ver)

			// Stale submission against version 1 must now be rejected without sending.
			f.d.openErr.Store(nil)
			f.d.liveMu.Lock()
			f.d.liveGate = drivertest.Gate{}
			f.d.liveMu.Unlock()
			stA, errA := f.submit(t, proto.SubmitParams{
				OperationID:              "op-stale-a",
				RouteID:                  f.routes["model-a"].RouteID,
				LocalRoute:               false,
				ExpectedSelectionVersion: &v1,
				Intent:                   "next",
				Text:                     "stale on A",
			})
			gotA, gotErrA := f.waitReply(t, stA, errA)
			require.That(t, errors.Is(gotErrA, catalog.ErrSelectionConflict), gotA, gotErrA)
			require.That(t, len(f.d.Dispatches()) == 0, f.d.Dispatches())

			// Selection version 2 survives daemon restart.
			row := f.persistedAfterRestart(t)
			require.That(t, row.SelectedRoute == f.routes["model-b"].RouteID && row.Thinking == "high" && row.SelectionVersion == 2, row)
		})
	}
}

// Deferred writers (DeferNextSelection: true) must NOT publish a new shared
// selection when CheckNext returns ErrBusy; they publish only once CheckNext
// succeeds and dispatch proceeds.
func TestDeferredCheckNextBusyDoesNotPublishSelectionPrematurely(t *testing.T) {
	firstEntered := make(chan struct{}, 1)
	firstRelease := make(chan struct{})
	secondEntered := make(chan struct{}, 1)
	secondRelease := make(chan struct{})
	unblockFirst := sync.OnceFunc(func() { close(firstRelease) })
	unblockSecond := sync.OnceFunc(func() { close(secondRelease) })

	var calls atomic.Int32
	checkNext := func(ctx context.Context) error {
		if calls.Add(1) == 1 {
			firstEntered <- struct{}{}
			select {
			case <-firstRelease:
				return driver.ErrBusy
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		secondEntered <- struct{}{}
		select {
		case <-secondRelease:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	f := newSelectionTimingFixture(t, driver.ExecutionPolicy{DeferNextSelection: true}, true, checkNext)
	// Register unblock cleanups AFTER newSelectionTimingFixture so LIFO order
	// releases any blocked CheckNext worker before s.wg.Wait().
	t.Cleanup(unblockFirst)
	t.Cleanup(unblockSecond)

	accepted := make(chan struct{}, 1)
	f.d.Plan("op-b", drivertest.Script{AfterAccept: drivertest.Gate{Entered: accepted}})

	type replySnapshot struct {
		status   proto.OperationStatus
		err      error
		selected string
		thinking string
		version  uint64
		queued   int
	}
	replyCh := make(chan replySnapshot, 1)
	v1 := uint64(1)
	params := proto.SubmitParams{
		OperationID:              "op-b",
		RouteID:                  f.routes["model-b"].RouteID,
		Thinking:                 "high",
		LocalRoute:               true,
		ExpectedSelectionVersion: &v1,
		Intent:                   "next",
		Text:                     "deferred on B",
	}
	// Capture queue and selection state synchronously on the actor when the
	// queued reply is produced, before the 100ms preflight retry timer can fire.
	ok := f.h.post(func() {
		err := f.h.submitInput(f.p, sessionCall{submit: &params}, func(res any, err error) {
			snap := replySnapshot{
				err:      err,
				selected: f.h.routes.selected,
				thinking: f.h.routes.thinking,
				version:  f.h.routes.version,
				queued:   f.h.routes.queue.len(),
			}
			if err == nil {
				snap.status = res.(proto.OperationStatus)
			}
			replyCh <- snap
		})
		if err != nil {
			replyCh <- replySnapshot{err: err}
		}
	})
	require.That(t, ok, "actor rejected submit")
	select {
	case <-firstEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("first CheckNext did not start")
	}

	// Before CheckNext succeeds, shared selection must remain model-a at version 1.
	sel, think, ver, _ := f.actorState(t)
	require.That(t, sel == f.routes["model-a"].RouteID && think == "low" && ver == 1, sel, think, ver)

	// Return ErrBusy from CheckNext: input requeues without publishing B.
	unblockFirst()
	var snap replySnapshot
	select {
	case snap = <-replyCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for queued reply")
	}
	require.NoError(t, snap.err)
	require.That(t, snap.status.State == "queued" && snap.queued == 1 &&
		snap.selected == f.routes["model-a"].RouteID && snap.thinking == "low" && snap.version == 1, snap)

	// Nudge preflight retry (idempotent if the 100ms timer already fired) and
	// wait until the second CheckNext is deterministically held at its gate.
	ok = f.h.post(func() { f.h.retryPreflight() })
	require.That(t, ok)
	select {
	case <-secondEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("second CheckNext did not start")
	}

	// Even during the second CheckNext attempt (before it succeeds), shared
	// selection must still remain model-a/low at version 1 with zero dispatches.
	sel, think, ver, _ = f.actorState(t)
	require.That(t, sel == f.routes["model-a"].RouteID && think == "low" && ver == 1, sel, think, ver)
	require.That(t, len(f.d.Dispatches()) == 0, f.d.Dispatches())
	unblockSecond()

	// Wait deterministically for the single native dispatch (selectDispatchRoute
	// runs synchronously on the actor before writeBound -> Send -> AfterAccept).
	select {
	case <-accepted:
	case <-time.After(3 * time.Second):
		t.Fatal("deferred dispatch was not accepted")
	}
	dispatches := f.d.Dispatches()
	require.That(t, len(dispatches) == 1 && dispatches[0].OperationID == "op-b" &&
		dispatches[0].Model == "model-b" && dispatches[0].Thinking == "high", dispatches)
	sel, think, ver, queued := f.actorState(t)
	require.That(t, sel == f.routes["model-b"].RouteID && think == "high" && ver == 2 && queued == 0, sel, think, ver, queued)
}
