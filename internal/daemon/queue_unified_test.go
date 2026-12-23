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

type queueTestDriver struct {
	*drivertest.Fake
	policy       driver.ExecutionPolicy
	mu           sync.Mutex
	openGate     drivertest.Gate
	openCount    atomic.Int32
	catalogCtxFn func(context.Context, driver.Model) context.Context
	liveGate     drivertest.Gate
	liveModelsFn func(context.Context, *driver.ModelList) ([]driver.RouteModel, error)
	checkNext    func(context.Context) error
	dequeue      func(context.Context) (driver.QueueSnapshot, error)
	sendDisp     func(driver.Input) driver.Disposition
	idleFn       func(context.Context) (bool, error)
	bindings     []driver.Binding
}

func (d *queueTestDriver) ExecutionPolicy() driver.ExecutionPolicy { return d.policy }

func (d *queueTestDriver) setIdleFn(fn func(context.Context) (bool, error)) {
	d.mu.Lock()
	d.idleFn = fn
	d.mu.Unlock()
}

func (d *queueTestDriver) setSendDisp(fn func(driver.Input) driver.Disposition) {
	d.mu.Lock()
	d.sendDisp = fn
	d.mu.Unlock()
}

func (d *queueTestDriver) setOpenGate(g drivertest.Gate) {
	d.mu.Lock()
	d.openGate = g
	d.mu.Unlock()
}

func (d *queueTestDriver) setLiveModelsFn(fn func(context.Context, *driver.ModelList) ([]driver.RouteModel, error)) {
	d.mu.Lock()
	d.liveModelsFn = fn
	d.mu.Unlock()
}

func (d *queueTestDriver) setCatalogCtxFn(fn func(context.Context, driver.Model) context.Context) {
	d.mu.Lock()
	d.catalogCtxFn = fn
	d.mu.Unlock()
}

func (d *queueTestDriver) CatalogContext(ctx context.Context, m driver.Model) context.Context {
	d.mu.Lock()
	fn := d.catalogCtxFn
	d.mu.Unlock()
	if fn != nil {
		return fn(ctx, m)
	}
	return ctx
}

func (d *queueTestDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	d.openCount.Add(1)
	d.mu.Lock()
	g := d.openGate
	d.mu.Unlock()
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
	b, err := d.Fake.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.bindings = append(d.bindings, b)
	hasCheck := d.checkNext != nil
	hasDequeue := d.dequeue != nil
	d.mu.Unlock()
	base := queueTestBinding{Binding: b, live: b.(driver.LiveCatalog), d: d}
	switch {
	case hasCheck && hasDequeue:
		return &queueTestFullBinding{queueTestBinding: base}, nil
	case hasCheck:
		return &queueTestCheckBinding{queueTestBinding: base}, nil
	case hasDequeue:
		return &queueTestDequeueBinding{queueTestBinding: base}, nil
	default:
		return &base, nil
	}
}

func (d *queueTestDriver) latestBinding() driver.Binding {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.bindings) == 0 {
		return nil
	}
	return d.bindings[len(d.bindings)-1]
}

type queueTestBinding struct {
	driver.Binding
	live driver.LiveCatalog
	d    *queueTestDriver
}

func (b *queueTestBinding) LiveModels(ctx context.Context, display *driver.ModelList) ([]driver.RouteModel, error) {
	b.d.mu.Lock()
	fn := b.d.liveModelsFn
	g := b.d.liveGate
	b.d.mu.Unlock()
	if fn != nil {
		return fn(ctx, display)
	}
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

func (b *queueTestBinding) Send(ctx context.Context, in driver.Input) (driver.Receipt, error) {
	return b.SendWritten(ctx, in, nil)
}

func (b *queueTestBinding) SendWritten(ctx context.Context, in driver.Input, written chan<- struct{}) (driver.Receipt, error) {
	r, err := b.Binding.(driver.WriteBarrier).SendWritten(ctx, in, written)
	b.d.mu.Lock()
	sendDisp := b.d.sendDisp
	b.d.mu.Unlock()
	if err == nil && r.State == driver.Accepted && sendDisp != nil {
		if disp := sendDisp(in); disp != "" {
			r.Disposition = disp
		}
		if b.d.policy.UnkeyedTurns {
			r.TurnID = ""
		}
	}
	return r, err
}

func (b *queueTestBinding) ConfirmIdle(ctx context.Context) (bool, error) {
	b.d.mu.Lock()
	idleFn := b.d.idleFn
	b.d.mu.Unlock()
	if idleFn != nil {
		return idleFn(ctx)
	}
	return b.Binding.(interface {
		ConfirmIdle(context.Context) (bool, error)
	}).ConfirmIdle(ctx)
}

func (b *queueTestBinding) ReadLiveHistory(ctx context.Context, after string) (driver.History, error) {
	return b.Binding.(driver.LiveHistoryReader).ReadLiveHistory(ctx, after)
}

type queueTestCheckBinding struct{ queueTestBinding }

func (b *queueTestCheckBinding) CheckNext(ctx context.Context) error { return b.d.checkNext(ctx) }

type queueTestDequeueBinding struct{ queueTestBinding }

func (b *queueTestDequeueBinding) Dequeue(ctx context.Context) (driver.QueueSnapshot, error) {
	return b.d.dequeue(ctx)
}

type queueTestFullBinding struct{ queueTestBinding }

func (b *queueTestFullBinding) CheckNext(ctx context.Context) error { return b.d.checkNext(ctx) }
func (b *queueTestFullBinding) Dequeue(ctx context.Context) (driver.QueueSnapshot, error) {
	return b.d.dequeue(ctx)
}

type syncQueueLedger struct {
	mu   sync.RWMutex
	base routeLedger
	cur  routeLedger
}

func (l *syncQueueLedger) current() routeLedger {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.cur
}

func (l *syncQueueLedger) set(next routeLedger) {
	l.mu.Lock()
	l.cur = next
	l.mu.Unlock()
}

func (l *syncQueueLedger) reset() { l.set(l.base) }

func (l *syncQueueLedger) RegisterOperation(ctx context.Context, op catalog.Operation, raw []byte) (catalog.Operation, bool, error) {
	return l.current().RegisterOperation(ctx, op, raw)
}

func (l *syncQueueLedger) AdvanceOperation(ctx context.Context, id, from, to, receipt, reason string) (catalog.Operation, error) {
	return l.current().AdvanceOperation(ctx, id, from, to, receipt, reason)
}

func (l *syncQueueLedger) CheckTail(ctx context.Context, id string) error {
	return l.current().CheckTail(ctx, id)
}

type unifiedQueueFixture struct {
	s      *Server
	h      *handle
	d      *queueTestDriver
	ledger *syncQueueLedger
	p1, p2 *peer
	routes map[string]proto.ModelRoute
	dbPath string
	cwd    string
	key    driver.NativeKey
}

func newUnifiedQueueFixture(t *testing.T, policy driver.ExecutionPolicy, caps driver.Capabilities, checkNext func(context.Context) error, dequeue func(context.Context) (driver.QueueSnapshot, error)) *unifiedQueueFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cwd := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "index.sqlite")
	tiers := map[string]string{"normal": "normal", "fast": "fast", "ultrafast": "ultrafast"}
	models := []driver.RouteModel{
		{Model: driver.Model{Provider: "prov", ID: "model-a"}, Thinking: []string{"low", "medium", "high"}, SpeedTiers: tiers, Images: true},
		{Model: driver.Model{Provider: "prov", ID: "model-b"}, Thinking: []string{"low", "medium", "high"}, SpeedTiers: tiers, Images: true},
		{Model: driver.Model{Provider: "prov", ID: "model-c"}, Thinking: []string{"low", "medium", "high"}, SpeedTiers: tiers, Images: true},
	}
	fake := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "scope", RouteModels: models})
	key := fake.Seed("sess-1", cwd, "", nil)
	drv := &queueTestDriver{Fake: fake, policy: policy, checkNext: checkNext, dequeue: dequeue}
	reg, err := driver.NewRegistry(driver.Instance{
		ID: "worker", Kind: "fake", Driver: drv, Health: driver.Ready, Capabilities: caps,
	})
	require.NoError(t, err)
	idx, err := catalog.Open(dbPath, backend.IndexFormat())
	require.NoError(t, err)
	ledger := &syncQueueLedger{base: idx, cur: idx}
	s := &Server{
		ctx: ctx, cancel: cancel, backends: reg, index: idx, ledger: ledger,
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
	member, err := idx.NativeRef(ctx, row.ID)
	require.NoError(t, err)
	require.That(t, member.Present())
	dir, err := s.catalogFor(ctx, cwd, "", nil, "worker")
	require.NoError(t, err)
	byModel := make(map[string]proto.ModelRoute, len(dir.rows))
	for _, r := range dir.rows {
		byModel[r.Model] = r
	}
	row, err = idx.SelectRoute(ctx, row.ID, byModel["model-a"].RouteID, "low", 0)
	require.NoError(t, err)

	h := newHandle(s, "", cwd)
	h.logicalID, h.source, h.availability = row.ID, "worker", "available"
	h.nativeRef = member
	h.state.ID = key.ID
	h.setSelection(row)
	h.routes.catalog = dir.rows
	h.routes.presentation.read = evidenceCurrent
	h.routes.presentation.verdict = evidenceAllowed
	w, err := h.routes.controller.Open(ctx, reg, "worker", driver.OpenRequest{Epoch: 1, CWD: cwd, Resume: &key})
	require.NoError(t, err)
	h.routes.writer, h.routes.writerInstance, h.routes.epoch = w, "worker", 1
	h.phase = proto.PhaseLive
	h.watchRoute(w)
	require.NoError(t, s.startHandle(h))

	p1Ctx, p1Cancel := context.WithCancel(ctx)
	p2Ctx, p2Cancel := context.WithCancel(ctx)
	p1 := &peer{s: s, ctx: p1Ctx, cancel: p1Cancel, device: "dev-1", out: make(chan outgoing, 128)}
	p2 := &peer{s: s, ctx: p2Ctx, cancel: p2Cancel, device: "dev-2", out: make(chan outgoing, 128)}
	_, ok := askActor(ctx, h, func() bool {
		h.subs[p1] = &transcriptWindow{}
		h.subs[p2] = &transcriptWindow{}
		return true
	})
	require.That(t, ok, "subscribe peers failed")
	return &unifiedQueueFixture{s: s, h: h, d: drv, ledger: ledger, p1: p1, p2: p2, routes: byModel, dbPath: dbPath, cwd: cwd, key: key}
}

func (f *unifiedQueueFixture) submitAs(t *testing.T, p *peer, v proto.SubmitParams) (proto.OperationStatus, error) {
	t.Helper()
	type res struct {
		st  proto.OperationStatus
		err error
	}
	ch := make(chan res, 1)
	ok := f.h.post(func() {
		err := f.h.submitInput(p, sessionCall{submit: &v}, func(a any, err error) {
			if err != nil {
				ch <- res{err: err}
				return
			}
			ch <- res{st: a.(proto.OperationStatus)}
		})
		if err != nil {
			ch <- res{err: err}
		}
	})
	require.That(t, ok, "actor rejected submit")
	select {
	case r := <-ch:
		return r.st, r.err
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for submit %q", v.OperationID)
		return proto.OperationStatus{}, nil
	}
}

func (f *unifiedQueueFixture) activeTurn(t *testing.T, opID string) string {
	t.Helper()
	var turn string
	waitQueueCondition(t, f.h, "active turn for "+opID, func() bool {
		for k, ops := range f.h.routes.turns {
			if slices.ContainsFunc(ops, func(o catalog.Operation) bool { return o.ID == opID }) {
				turn = k
				return true
			}
		}
		return false
	})
	return turn
}

func (f *unifiedQueueFixture) settleTurn(t *testing.T, opID string) {
	t.Helper()
	turn := f.activeTurn(t, opID)
	require.NoError(t, f.d.Emit(f.d.latestBinding(), driver.Event{Kind: driver.TurnEnded, TurnID: turn}))
	waitOpState(t, f.s.index, opID, "completed")
}

func waitQueueCondition(t *testing.T, h *handle, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		matched, ok := askActor(t.Context(), h, cond)
		if ok && matched {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func waitOpState(t *testing.T, idx *catalog.Store, id, state string) catalog.Operation {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var last catalog.Operation
	for time.Now().Before(deadline) {
		row, err := idx.Operation(t.Context(), id)
		if err == nil {
			last = row
			if row.State == state {
				return row
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for op %q to reach %q (last=%+v)", id, state, last)
	return last
}

// 1. Multiple clients submitting ordinary inputs concurrently preserve strict FIFO,
// multi-client queue consistency, exact memory accounting, and idempotency.
func TestUnifiedQueueConcurrentClientsFIFO(t *testing.T) {
	f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{}, driver.Capabilities{SetThinking: true}, nil, nil)
	v1 := uint64(1)
	runParams := proto.SubmitParams{
		OperationID: "run", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
	}
	st, err := f.submitAs(t, f.p1, runParams)
	require.NoError(t, err)
	require.That(t, st.State == "accepted", st)

	// Two peers submit 3 queued inputs each concurrently.
	const perPeer = 3
	var wg sync.WaitGroup
	errs := make(chan error, perPeer*2)
	for peerIdx, p := range []*peer{f.p1, f.p2} {
		wg.Add(1)
		go func(idx int, client *peer) {
			defer wg.Done()
			for i := range perPeer {
				id := "p" + strconv.Itoa(idx+1) + "-" + strconv.Itoa(i+1)
				s, e := f.submitAs(t, client, proto.SubmitParams{
					OperationID: id, RouteID: f.routes["model-a"].RouteID,
					ExpectedSelectionVersion: &v1, Intent: "next", Text: "msg-" + id,
				})
				if e != nil {
					errs <- e
					return
				}
				if s.State != "queued" {
					errs <- errors.New("expected queued state for " + id + ", got " + s.State)
					return
				}
			}
		}(peerIdx, p)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		require.NoError(t, e)
	}

	var admittedOrder []string
	var queuedBytes int64
	_, ok := askActor(t.Context(), f.h, func() bool {
		require.That(t, f.h.routes.queue.len() == perPeer*2, f.h.routes.queue.len())
		queuedBytes = f.h.routes.queue.bytes
		for _, j := range f.h.routes.queue.waiting {
			admittedOrder = append(admittedOrder, j.op.ID)
		}
		meta := f.h.snapshot.Meta
		require.That(t, len(meta.QueuedPreviews) == perPeer*2, meta.QueuedPreviews)
		for _, id := range admittedOrder {
			require.That(t, meta.QueuedPreviews[id].Text == "msg-"+id, id, meta.QueuedPreviews)
		}
		return true
	})
	require.That(t, ok)
	require.That(t, queuedBytes > 0 && f.s.queueMemory.Load() == queuedBytes, queuedBytes, f.s.queueMemory.Load())

	// Drain run + all 6 queued turns in strict FIFO order.
	f.settleTurn(t, "run")
	for _, id := range admittedOrder {
		f.settleTurn(t, id)
	}

	wantOrder := append([]string{"run"}, admittedOrder...)
	var gotOrder []string
	for _, in := range f.d.Dispatches() {
		gotOrder = append(gotOrder, in.OperationID)
	}
	require.That(t, slices.Equal(gotOrder, wantOrder), gotOrder, wantOrder)
	require.That(t, f.d.Counts().NativeSends == len(wantOrder), f.d.Counts())

	// Idempotent resubmit of a completed operation returns the receipt with zero extra dispatch.
	replay, err := f.submitAs(t, f.p2, proto.SubmitParams{
		OperationID: admittedOrder[0], RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "msg-" + admittedOrder[0],
	})
	require.NoError(t, err)
	require.That(t, replay.State == "completed" && f.d.Counts().NativeSends == len(wantOrder), replay, f.d.Counts())
	require.That(t, f.s.queueMemory.Load() == 0, f.s.queueMemory.Load())
}

// 2. Cancellation while the head is waiting for preflight (initial CheckNext,
// retried CheckNext, and non-deferred live catalog check) cancels cleanly with
// zero native sends and dispatches the next queued item.
func TestUnifiedQueueCancelHeadDuringPreflight(t *testing.T) {
	for _, tc := range []struct {
		name     string
		deferred bool
		retry    bool
	}{
		{name: "initial_check_next", deferred: true, retry: false},
		{name: "retried_check_next", deferred: true, retry: true},
		{name: "initial_live_catalog", deferred: false, retry: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entered := make(chan struct{}, 2)
			release := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			var armed atomic.Bool
			var calls atomic.Int32
			var checkNext func(context.Context) error
			var policy driver.ExecutionPolicy
			if tc.deferred {
				policy.DeferNextSelection = true
				checkNext = func(ctx context.Context) error {
					if !armed.Load() {
						return nil
					}
					n := calls.Add(1)
					if tc.retry && n == 1 {
						return driver.ErrBusy
					}
					if n == 1 || (tc.retry && n == 2) {
						entered <- struct{}{}
						select {
						case <-release:
							return nil
						case <-ctx.Done():
							return ctx.Err()
						}
					}
					return nil
				}
			}
			f := newUnifiedQueueFixture(t, policy, driver.Capabilities{SetThinking: true}, checkNext, nil)
			t.Cleanup(unblock)

			v1 := uint64(1)
			st, err := f.submitAs(t, f.p1, proto.SubmitParams{
				OperationID: "run", RouteID: f.routes["model-a"].RouteID,
				ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
			})
			require.NoError(t, err)
			require.That(t, st.State == "accepted", st)

			for _, id := range []string{"head", "tail"} {
				st, err := f.submitAs(t, f.p1, proto.SubmitParams{
					OperationID: id, RouteID: f.routes["model-a"].RouteID,
					ExpectedSelectionVersion: &v1, Intent: "next", Text: id,
				})
				require.NoError(t, err)
				require.That(t, st.State == "queued", st)
			}

			armed.Store(true)
			if !tc.deferred {
				f.d.mu.Lock()
				f.d.liveGate = drivertest.Gate{Entered: entered, Release: release}
				f.d.mu.Unlock()
			}
			f.settleTurn(t, "run")

			if tc.retry {
				// Wait until first CheckNext returned ErrBusy and requeued head, then nudge retry.
				waitQueueCondition(t, f.h, "requeued head", func() bool {
					return f.h.routes.queue.len() == 2 && f.h.routes.queue.head().op.ID == "head" && f.h.routes.preflightRetry != nil
				})
				require.That(t, f.h.post(func() { f.h.retryPreflight() }))
			}
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("head did not enter preflight gate")
			}

			// Allow tail's LiveModels call to proceed immediately once head is cancelled.
			if !tc.deferred {
				f.d.mu.Lock()
				f.d.liveGate = drivertest.Gate{}
				f.d.mu.Unlock()
			}

			cancelled, ok := askActor(t.Context(), f.h, func() struct {
				res any
				err error
			} {
				r, e := f.h.cancelRoute("head")
				return struct {
					res any
					err error
				}{r, e}
			})
			require.That(t, ok && cancelled.err == nil, ok, cancelled.err)
			require.That(t, cancelled.res.(proto.OperationStatus).State == "cancelled", cancelled.res)

			// Release the stale preflight worker for head and settle tail.
			unblock()
			f.settleTurn(t, "tail")

			var sent []string
			for _, in := range f.d.Dispatches() {
				sent = append(sent, in.OperationID)
			}
			require.That(t, slices.Equal(sent, []string{"run", "tail"}), sent)
			require.That(t, f.d.Counts().NativeSends == 2, f.d.Counts())
			require.That(t, waitOpState(t, f.s.index, "head", "cancelled").State == "cancelled")
			_, ok = askActor(t.Context(), f.h, func() bool {
				require.That(t, f.h.routes.queue.len() == 0 && f.h.routes.queue.bytes == 0 && f.h.routes.preflightRetry == nil)
				return true
			})
			require.That(t, ok)
			require.That(t, f.s.queueMemory.Load() == 0, f.s.queueMemory.Load())
		})
	}
}

// 3. Stop (session.abort) racing with queue dispatch pauses and requeues the head
// without leaking a native write on both non-deferred and deferred writers.
func TestUnifiedQueueStopRacesWithDispatch(t *testing.T) {
	for _, deferred := range []bool{false, true} {
		name := "non_deferred"
		if deferred {
			name = "deferred"
		}
		t.Run(name, func(t *testing.T) {
			entered := make(chan struct{}, 1)
			release := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			var armed atomic.Bool
			var gateOnce atomic.Bool
			var checkNext func(context.Context) error
			var policy driver.ExecutionPolicy
			if deferred {
				policy.DeferNextSelection = true
				checkNext = func(ctx context.Context) error {
					if !armed.Load() {
						return nil
					}
					if gateOnce.CompareAndSwap(false, true) {
						entered <- struct{}{}
						select {
						case <-release:
							return nil
						case <-ctx.Done():
							return ctx.Err()
						}
					}
					return nil
				}
			}
			f := newUnifiedQueueFixture(t, policy, driver.Capabilities{SetThinking: true}, checkNext, nil)
			t.Cleanup(unblock)

			v1 := uint64(1)
			st, err := f.submitAs(t, f.p1, proto.SubmitParams{
				OperationID: "run", RouteID: f.routes["model-a"].RouteID,
				ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
			})
			require.NoError(t, err)
			require.That(t, st.State == "accepted", st)

			for _, id := range []string{"head", "tail"} {
				q, err := f.submitAs(t, f.p1, proto.SubmitParams{
					OperationID: id, RouteID: f.routes["model-a"].RouteID,
					ExpectedSelectionVersion: &v1, Intent: "next", Text: id,
				})
				require.NoError(t, err)
				require.That(t, q.State == "queued", q)
			}

			armed.Store(true)
			if !deferred {
				f.d.mu.Lock()
				f.d.liveGate = drivertest.Gate{Entered: entered, Release: release}
				f.d.mu.Unlock()
			}
			f.settleTurn(t, "run")

			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("head did not enter preflight gate")
			}

			if !deferred {
				f.d.mu.Lock()
				f.d.liveGate = drivertest.Gate{}
				f.d.mu.Unlock()
			}

			// Abort while head is still in dispatchPreparing (before send_attempting).
			abortPeer := &peer{s: f.s, ctx: f.s.ctx, cancel: func() {}, out: make(chan outgoing, 4)}
			_, ok := askActor(t.Context(), f.h, func() bool {
				f.h.routeRequestReady(abortPeer, sessionCall{Frame: proto.Frame{ID: 42, Method: proto.MethodSessionAbort}})
				return true
			})
			require.That(t, ok)
			select {
			case msg := <-abortPeer.out:
				var frame proto.Frame
				require.NoError(t, decode(msg.data, &frame))
				require.That(t, frame.Error != nil && frame.Error.Reason == "dispatch_pending", frame.Error)
			case <-time.After(3 * time.Second):
				t.Fatal("missing abort reply")
			}
			_, ok = askActor(t.Context(), f.h, func() bool {
				require.That(t, f.h.routes.paused && f.h.snapshot.Meta.QueuePaused, "abort did not publish QueuePaused")
				return true
			})
			require.That(t, ok)

			// Release preflight: head must requeue paused ahead of tail with zero native send.
			unblock()
			waitQueueCondition(t, f.h, "head requeued paused", func() bool {
				return f.h.routes.sending == nil && f.h.routes.paused &&
					f.h.routes.queue.len() == 2 && f.h.routes.queue.head().op.ID == "head"
			})
			require.That(t, f.d.Counts().NativeSends == 1, "head leaked native send after abort", f.d.Counts())
			_, ok = askActor(t.Context(), f.h, func() bool {
				q := &f.h.routes.queue
				require.That(t, q.waiting[0].op.ID == "head" && q.waiting[1].op.ID == "tail", q.waiting)
				require.That(t, q.bytes == q.waiting[0].bytes+q.waiting[1].bytes && f.s.queueMemory.Load() == q.bytes)
				require.That(t, f.h.routes.preflightRetry == nil, "paused requeue armed retry timer")
				return true
			})
			require.That(t, ok)

			// Explicit resume dispatches head then tail in FIFO order.
			resErr, ok := askActor(t.Context(), f.h, func() error {
				return f.h.resumeQueue(func() error { return f.s.index.CheckTail(t.Context(), f.h.logicalID) })
			})
			require.That(t, ok && resErr == nil, ok, resErr)
			f.settleTurn(t, "head")
			f.settleTurn(t, "tail")

			var sent []string
			for _, in := range f.d.Dispatches() {
				sent = append(sent, in.OperationID)
			}
			require.That(t, slices.Equal(sent, []string{"run", "head", "tail"}), sent)
			require.That(t, f.s.queueMemory.Load() == 0, f.s.queueMemory.Load())
		})
	}
}

// 4. Native input consumption racing with withdrawal matches tail-first on success
// and marks only captured native-queued operations as terminal_unknown on ErrDeliveryUnknown.
func TestUnifiedQueueNativeConsumptionRacesWithdrawal(t *testing.T) {
	for _, mode := range []string{"partial_consumed_head", "unknown_withdrawal"} {
		t.Run(mode, func(t *testing.T) {
			entered := make(chan struct{}, 1)
			release := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			dequeueFn := func(ctx context.Context) (driver.QueueSnapshot, error) {
				entered <- struct{}{}
				select {
				case <-release:
				case <-ctx.Done():
					return driver.QueueSnapshot{}, ctx.Err()
				}
				if mode == "unknown_withdrawal" {
					return driver.QueueSnapshot{}, driver.ErrDeliveryUnknown
				}
				// Head steer ("s1") was already consumed before clear_queue executed;
				// only tail steer ("s2") and followUp ("f1") were actually withdrawn.
				return driver.QueueSnapshot{Steering: []string{"same"}, FollowUp: []string{"later"}}, nil
			}
			caps := driver.Capabilities{SetThinking: true, Steer: true, FollowUp: true, Dequeue: true}
			policy := driver.ExecutionPolicy{UnkeyedTurns: true}
			var idleReady atomic.Bool
			f := newUnifiedQueueFixture(t, policy, caps, nil, dequeueFn)
			t.Cleanup(unblock)
			f.d.setIdleFn(func(context.Context) (bool, error) { return idleReady.Load(), nil })
			f.d.setSendDisp(func(in driver.Input) driver.Disposition {
				if in.Intent == "steer" || in.Intent == "followUp" {
					return driver.Queued
				}
				return driver.Started
			})

			v1 := uint64(1)
			st, err := f.submitAs(t, f.p1, proto.SubmitParams{
				OperationID: "run", RouteID: f.routes["model-a"].RouteID,
				ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
			})
			require.NoError(t, err)
			require.That(t, st.State == "accepted", st)
			require.NoError(t, f.d.Emit(f.d.latestBinding(), driver.Event{Kind: driver.TurnStarted}))

			for _, item := range []struct{ id, intent, text string }{
				{"s1", "steer", "same"},
				{"s2", "steer", "same"},
				{"f1", "followUp", "later"},
			} {
				op, err := f.submitAs(t, f.p1, proto.SubmitParams{
					OperationID: item.id, RouteID: f.routes["model-a"].RouteID,
					ExpectedSelectionVersion: &v1, Intent: item.intent, Text: item.text,
				})
				require.NoError(t, err)
				require.That(t, op.State == "accepted", item.id, op)
			}

			dp := &peer{s: f.s, ctx: f.s.ctx, cancel: func() {}, out: make(chan outgoing, 4)}
			deqErr, ok := askActor(t.Context(), f.h, func() error {
				return f.h.routeDequeue(dp, 99)
			})
			require.That(t, ok && deqErr == nil, ok, deqErr)
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("dequeue did not start")
			}
			unblock()

			var frame proto.Frame
			select {
			case msg := <-dp.out:
				require.NoError(t, decode(msg.data, &frame))
			case <-time.After(3 * time.Second):
				t.Fatal("missing dequeue reply")
			}

			if mode == "partial_consumed_head" {
				require.That(t, frame.Error == nil, frame.Error)
				var res proto.DequeueResult
				require.NoError(t, decode(frame.Result, &res))
				require.That(t, slices.Equal(res.Steering, []string{"same"}) && slices.Equal(res.FollowUp, []string{"later"}), res)
				// Tail match withdraws s2 and f1, leaving consumed s1 with the running turn.
				require.That(t, waitOpState(t, f.s.index, "s2", "failed").Reason == "dequeued")
				require.That(t, waitOpState(t, f.s.index, "f1", "failed").Reason == "dequeued")
				s1, err := f.s.index.Operation(t.Context(), "s1")
				require.NoError(t, err)
				require.That(t, s1.State == "accepted" && s1.Reason == "", s1)
				idleReady.Store(true)
				require.NoError(t, f.d.Emit(f.d.latestBinding(), driver.Event{Kind: driver.TurnEnded}))
				waitOpState(t, f.s.index, "run", "completed")
				waitOpState(t, f.s.index, "s1", "completed")
			} else {
				require.That(t, frame.Error != nil && frame.Error.Code == proto.CodeUnknown, frame.Error)
				for _, id := range []string{"s1", "s2", "f1"} {
					op, err := f.s.index.Operation(t.Context(), id)
					require.NoError(t, err)
					require.That(t, op.State == "accepted" && op.Reason == "terminal_unknown", id, op)
				}
				runOp, err := f.s.index.Operation(t.Context(), "run")
				require.NoError(t, err)
				require.That(t, runOp.State == "accepted" && runOp.Reason == "", runOp)
			}
			require.That(t, f.d.Counts().NativeSends == 4, f.d.Counts())
		})
	}
}

// 5. Model, thinking, and speed changes while messages are queued preserve each
// submission's frozen settings independently of later route selections.
func TestUnifiedQueueModelThinkingSpeedPreserved(t *testing.T) {
	f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{}, driver.Capabilities{SetThinking: true}, nil, nil)
	v1 := uint64(1)
	st, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "run", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "turn-0",
	})
	require.NoError(t, err)
	require.That(t, st.State == "accepted", st)

	// Queue q1 with localRoute=true (model-b, high, fast).
	q1, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "q1", RouteID: f.routes["model-b"].RouteID, Thinking: "high", Speed: "fast",
		LocalRoute: true, ExpectedSelectionVersion: &v1, Intent: "next", Text: "turn-1",
	})
	require.NoError(t, err)
	require.That(t, q1.State == "queued", q1)

	// Peer 2 changes shared selection to model-c/medium (v1 -> v2) and queues q2 (ultrafast).
	selRes, ok := askActor(t.Context(), f.h, func() struct {
		res any
		err error
	} {
		r, e := f.h.selectRoute(f.p2, proto.SelectRouteParams{
			RouteID: f.routes["model-c"].RouteID, Thinking: "medium", ExpectedSelectionVersion: &v1,
		})
		return struct {
			res any
			err error
		}{r, e}
	})
	require.That(t, ok && selRes.err == nil && selRes.res.(proto.SelectionResult).SelectionVersion == 2, selRes)

	v2 := uint64(2)
	q2, err := f.submitAs(t, f.p2, proto.SubmitParams{
		OperationID: "q2", RouteID: f.routes["model-c"].RouteID, Speed: "ultrafast",
		LocalRoute: false, ExpectedSelectionVersion: &v2, Intent: "next", Text: "turn-2",
	})
	require.NoError(t, err)
	require.That(t, q2.State == "queued", q2)

	// Peer 1 queues q3 with localRoute=true (model-a, low, normal).
	q3, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "q3", RouteID: f.routes["model-a"].RouteID, Thinking: "low", Speed: "normal",
		LocalRoute: true, ExpectedSelectionVersion: &v2, Intent: "next", Text: "turn-3",
	})
	require.NoError(t, err)
	require.That(t, q3.State == "queued", q3)

	f.settleTurn(t, "run")
	f.settleTurn(t, "q1")
	f.settleTurn(t, "q2")
	f.settleTurn(t, "q3")

	got := f.d.Dispatches()
	require.That(t, len(got) == 4, got)
	want := []struct{ id, model, thinking, speed string }{
		{"run", "model-a", "low", ""},
		{"q1", "model-b", "high", "fast"},
		{"q2", "model-c", "medium", "ultrafast"},
		{"q3", "model-a", "low", "normal"},
	}
	for i, w := range want {
		require.Thatf(t, got[i].OperationID == w.id && got[i].Model == w.model &&
			got[i].Thinking == w.thinking && got[i].Speed == w.speed,
			"dispatch[%d] = %+v, want %+v", i, got[i], w)
	}
	require.That(t, f.s.queueMemory.Load() == 0, f.s.queueMemory.Load())
}

type failingRegLedger struct {
	routeLedger
	failID string
	err    error
}

func (l failingRegLedger) RegisterOperation(ctx context.Context, op catalog.Operation, raw []byte) (catalog.Operation, bool, error) {
	if op.ID == l.failID {
		return catalog.Operation{}, false, l.err
	}
	return l.routeLedger.RegisterOperation(ctx, op, raw)
}

// 6. Ledger failure during queue registration: uncommitted rollback releases memory,
// while commit-lost readback preserves the queued input paused without auto-dispatch.
func TestUnifiedQueueLedgerFailureOnRegistration(t *testing.T) {
	t.Run("rollback", func(t *testing.T) {
		f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{}, driver.Capabilities{SetThinking: true}, nil, nil)
		v1 := uint64(1)
		st, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: "run", RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
		})
		require.NoError(t, err)
		require.That(t, st.State == "accepted", st)

		f.ledger.set(failingRegLedger{routeLedger: f.ledger.base, failID: "q-fail", err: errors.New("sqlite busy")})
		_, err = f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: "q-fail", RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: "rolled back",
		})
		require.That(t, err != nil, "expected registration error")
		f.ledger.reset()

		_, ok := askActor(t.Context(), f.h, func() bool {
			require.That(t, f.h.routes.queue.len() == 0 && f.h.routes.queue.bytes == 0 && !f.h.routes.paused)
			return true
		})
		require.That(t, ok)
		require.That(t, f.s.queueMemory.Load() == 0 && f.d.Counts().NativeSends == 1)
	})

	t.Run("commit_lost_readback", func(t *testing.T) {
		f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{}, driver.Capabilities{SetThinking: true}, nil, nil)
		v1 := uint64(1)
		st, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: "run", RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
		})
		require.NoError(t, err)
		require.That(t, st.State == "accepted", st)

		f.ledger.set(&reviewFaultLedger{routeLedger: f.ledger.base, id: "q-lost", state: "registration_commit"})
		q, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: "q-lost", RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: "preserved body",
		})
		f.ledger.reset()
		require.NoError(t, err)
		require.That(t, q.State == "queued", q)

		// Settling the active turn must NOT auto-dispatch the paused readback entry.
		f.settleTurn(t, "run")
		_, ok := askActor(t.Context(), f.h, func() bool {
			require.That(t, f.h.routes.paused && f.h.routes.queue.len() == 1 && f.h.routes.queue.head().op.ID == "q-lost")
			require.That(t, f.h.routes.queue.bytes > 0 && f.s.queueMemory.Load() == f.h.routes.queue.bytes)
			return true
		})
		require.That(t, ok)
		require.That(t, f.d.Counts().NativeSends == 1, f.d.Counts())

		// Cancel cleanly and verify exact memory release.
		_, ok = askActor(t.Context(), f.h, func() bool {
			res, err := f.h.cancelRoute("q-lost")
			require.NoError(t, err)
			require.That(t, res.(proto.OperationStatus).State == "cancelled", res)
			return true
		})
		require.That(t, ok)
		require.That(t, f.s.queueMemory.Load() == 0 && f.d.Counts().NativeSends == 1)
	})
}

// 7. Writer replacement during pending queue recovery preserves queued inputs
// across writer exit during initial preflight and dispatches them on the new epoch.
func TestUnifiedQueueWriterReplacementDuringRecovery(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var armed atomic.Bool
	var firstCheck atomic.Bool
	checkNext := func(ctx context.Context) error {
		if !armed.Load() {
			return nil
		}
		if firstCheck.CompareAndSwap(false, true) {
			entered <- struct{}{}
			select {
			case <-release:
				return driver.ErrClosed
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	policy := driver.ExecutionPolicy{DeferNextSelection: true, EOF: driver.ReleaseOnEOF}
	f := newUnifiedQueueFixture(t, policy, driver.Capabilities{SetThinking: true}, checkNext, nil)
	t.Cleanup(unblock)

	v1 := uint64(1)
	st, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "run", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
	})
	require.NoError(t, err)
	require.That(t, st.State == "accepted", st)

	for _, id := range []string{"q1", "q2"} {
		q, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: id, RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: id,
		})
		require.NoError(t, err)
		require.That(t, q.State == "queued", q)
	}

	// Settle active turn so q1 enters initial CheckNext preflight, then close writer 1.
	armed.Store(true)
	f.settleTurn(t, "run")
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("q1 did not enter initial CheckNext")
	}
	w1 := f.d.latestBinding()
	require.NoError(t, w1.Close())
	unblock()

	waitQueueCondition(t, f.h, "writer released and queue preserved paused", func() bool {
		return f.h.routes.writer == nil && f.h.routes.paused && f.h.routes.sending == nil &&
			f.h.routes.queue.len() == 2 && f.h.routes.queue.waiting[0].op.ID == "q1" && f.h.routes.queue.waiting[1].op.ID == "q2"
	})
	require.That(t, f.d.Counts().NativeSends == 1, f.d.Counts())

	// Explicit resume opens replacement writer (epoch 2) and dispatches [q1, q2].
	resErr, ok := askActor(t.Context(), f.h, func() error {
		return f.h.resumeQueue(func() error { return f.s.index.CheckTail(t.Context(), f.h.logicalID) })
	})
	require.That(t, ok && resErr == nil, ok, resErr)

	f.settleTurn(t, "q1")
	f.settleTurn(t, "q2")

	var sent []string
	for _, in := range f.d.Dispatches() {
		sent = append(sent, in.OperationID)
	}
	require.That(t, slices.Equal(sent, []string{"run", "q1", "q2"}), sent)
	_, ok = askActor(t.Context(), f.h, func() bool {
		require.That(t, f.h.routes.epoch == 2 && f.h.routes.queue.len() == 0 && f.h.routes.queue.bytes == 0)
		return true
	})
	require.That(t, ok)
	require.That(t, f.d.Counts().Opened == 2 && f.s.queueMemory.Load() == 0, f.d.Counts(), f.s.queueMemory.Load())
}

// 8. Connection loss does not drop or resend queued inputs; a reconnected client
// reads durable receipts and idempotent submission returns the existing outcome.
func TestUnifiedQueueConnectionLossAndReceiptLookup(t *testing.T) {
	f := newUnifiedQueueFixture(t, driver.ExecutionPolicy{}, driver.Capabilities{SetThinking: true}, nil, nil)

	v1 := uint64(1)
	st, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "run", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
	})
	require.NoError(t, err)
	require.That(t, st.State == "accepted", st)

	qParams := proto.SubmitParams{
		OperationID: "after-drop", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "survives disconnect",
	}
	q, err := f.submitAs(t, f.p1, qParams)
	require.NoError(t, err)
	require.That(t, q.State == "queued", q)

	// Simulate p1 disconnecting before q dispatches.
	f.p1.cancel()
	_, ok := askActor(t.Context(), f.h, func() bool {
		f.h.removeSubscriber(f.p1)
		return true
	})
	require.That(t, ok)

	f.settleTurn(t, "run")
	f.settleTurn(t, "after-drop")

	// Reconnected peer p2 queries durable receipt and verifies idempotency & conflict guard.
	got, err := f.s.index.Operation(t.Context(), "after-drop")
	require.NoError(t, err)
	require.That(t, got.State == "completed" && got.ID == "after-drop", got)

	replay, err := f.submitAs(t, f.p2, qParams)
	require.NoError(t, err)
	require.That(t, replay.State == "completed" && replay.OperationID == "after-drop", replay)

	conflictParams := qParams
	conflictParams.Text = "mutated payload"
	_, err = f.submitAs(t, f.p2, conflictParams)
	require.That(t, errors.Is(err, catalog.ErrConflict), err)
	require.That(t, f.d.Counts().NativeSends == 2 && f.s.queueMemory.Load() == 0, f.d.Counts(), f.s.queueMemory.Load())
}

// 9. Cross-instance handoff moves only the initiating sender's consecutive
// target-bound queued inputs while isolating other senders and source-bound entries.
func TestUnifiedQueueHandoffWithLaterMessages(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cwd := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "index.sqlite")
	srcFake := drivertest.New(drivertest.Config{
		Kind: "fake", Namespace: "src", ContextBytes: 65536, PublicHistory: []string{"seed", "first"},
		Models: []driver.Model{{Provider: "p", ID: "src-model"}},
	})
	dstFake := drivertest.New(drivertest.Config{
		Kind: "fake", Namespace: "dst", ContextBytes: 65536,
		Models: []driver.Model{{Provider: "p", ID: "dst-model"}},
	})
	srcKey := srcFake.Seed("src-1", cwd, "r1", []driver.Record{{ID: "r1", Role: "user", Text: "seed"}})
	srcDrv := &queueTestDriver{Fake: srcFake}
	dstDrv := &queueTestDriver{Fake: dstFake}
	reg, err := driver.NewRegistry(
		driver.Instance{ID: "src", Kind: "fake", Driver: srcDrv, Health: driver.Ready},
		driver.Instance{ID: "dst", Kind: "fake", Driver: dstDrv, Health: driver.Ready},
	)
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
	routes := map[string]proto.ModelRoute{}
	for _, r := range dir.rows {
		routes[r.BackendID] = r
	}
	row, err = idx.SelectRoute(ctx, row.ID, routes["src"].RouteID, "", 0)
	require.NoError(t, err)

	h := newHandle(s, "", cwd)
	h.logicalID, h.source, h.availability = row.ID, "src", "available"
	h.nativeRef = member
	h.state.ID = srcKey.ID
	h.setSelection(row)
	h.routes.catalog = dir.rows
	h.routes.presentation.read = evidenceCurrent
	h.routes.presentation.verdict = evidenceAllowed
	w, err := h.routes.controller.Open(ctx, reg, "src", driver.OpenRequest{Epoch: 1, CWD: cwd, Resume: &srcKey})
	require.NoError(t, err)
	h.routes.writer, h.routes.writerInstance, h.routes.epoch = w, "src", 1
	h.phase = proto.PhaseLive
	h.watchRoute(w)
	require.NoError(t, s.startHandle(h))

	p1 := &peer{s: s, ctx: ctx, cancel: cancel, device: "dev-1", out: make(chan outgoing, 64)}
	p2 := &peer{s: s, ctx: ctx, cancel: cancel, device: "dev-2", out: make(chan outgoing, 64)}
	_, ok := askActor(ctx, h, func() bool {
		h.subs[p1] = &transcriptWindow{}
		h.subs[p2] = &transcriptWindow{}
		return true
	})
	require.That(t, ok)

	f := &unifiedQueueFixture{s: s, h: h, d: srcDrv, p1: p1, p2: p2, cwd: cwd}
	v1 := uint64(1)
	st, err := f.submitAs(t, p1, proto.SubmitParams{
		OperationID: "run", RouteID: routes["src"].RouteID, ExpectedSelectionVersion: &v1, Intent: "next", Text: "first",
	})
	require.NoError(t, err)
	require.That(t, st.State == "accepted", st)

	// Queue interleaved messages: p1->dst (h1), p2->src (p2-src), p1->dst (h2), p1->src (p1-src).
	for _, item := range []struct {
		p     *peer
		id    string
		route string
	}{
		{p1, "h1", routes["dst"].RouteID},
		{p2, "p2-src", routes["src"].RouteID},
		{p1, "h2", routes["dst"].RouteID},
		{p1, "p1-src", routes["src"].RouteID},
	} {
		q, err := f.submitAs(t, item.p, proto.SubmitParams{
			OperationID: item.id, RouteID: item.route, LocalRoute: true,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: item.id,
		})
		require.NoError(t, err)
		require.That(t, q.State == "queued", item.id, q)
	}

	// Settle active turn on src -> h1 triggers handoff to dst and adopts h2.
	f.settleTurn(t, "run")
	h1Op := waitOpState(t, idx, "h1", "accepted")
	require.That(t, h1Op.OriginID == row.ID && h1Op.LogicalID != row.ID, h1Op)

	dstHandle := s.recoveryHandle(h1Op.LogicalID)
	require.That(t, dstHandle != nil, "missing destination handle")
	dstFix := &unifiedQueueFixture{s: s, h: dstHandle, d: dstDrv}
	dstFix.settleTurn(t, "h1")
	dstFix.settleTurn(t, "h2")

	// Meanwhile p2-src and p1-src stay on src and execute in FIFO order.
	f.settleTurn(t, "p2-src")
	f.settleTurn(t, "p1-src")

	h2Op := waitOpState(t, idx, "h2", "completed")
	require.That(t, h2Op.LogicalID == h1Op.LogicalID && h2Op.OriginID == row.ID, h2Op)
	p2Op := waitOpState(t, idx, "p2-src", "completed")
	p1Op := waitOpState(t, idx, "p1-src", "completed")
	require.That(t, p2Op.LogicalID == row.ID && p2Op.OriginID == "" && p1Op.LogicalID == row.ID && p1Op.OriginID == "")

	var srcSent, dstSent []string
	for _, in := range srcDrv.Dispatches() {
		srcSent = append(srcSent, in.OperationID)
	}
	for _, in := range dstDrv.Dispatches() {
		dstSent = append(dstSent, in.OperationID)
	}
	require.That(t, slices.Equal(srcSent, []string{"run", "p2-src", "p1-src"}), srcSent)
	require.That(t, slices.Equal(dstSent, []string{"h1", "h2"}), dstSent)
	require.That(t, dstDrv.Counts().Created == 1 && s.queueMemory.Load() == 0, dstDrv.Counts(), s.queueMemory.Load())
}

// 10. Queue memory accounting stays exact across admission limits, preflight headroom
// protection, failed/succeeded cancellations, and actor teardown.
func TestUnifiedQueueMemoryAccountingAndPreflightHeadroom(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var armed atomic.Bool
	var checkCalls atomic.Int32
	checkNext := func(ctx context.Context) error {
		if !armed.Load() {
			return nil
		}
		if checkCalls.Add(1) == 1 {
			entered <- struct{}{}
			select {
			case <-release:
				return driver.ErrBusy
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return driver.ErrBusy
	}
	policy := driver.ExecutionPolicy{DeferNextSelection: true}
	f := newUnifiedQueueFixture(t, policy, driver.Capabilities{SetThinking: true}, checkNext, nil)
	t.Cleanup(unblock)

	v1 := uint64(1)
	st, err := f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "run", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "active",
	})
	require.NoError(t, err)
	require.That(t, st.State == "accepted", st)

	// Fill to exact maxQueuedInputs (8).
	for i := range maxQueuedInputs {
		id := "q" + strconv.Itoa(i+1)
		q, err := f.submitAs(t, f.p1, proto.SubmitParams{
			OperationID: id, RouteID: f.routes["model-a"].RouteID,
			ExpectedSelectionVersion: &v1, Intent: "next", Text: id,
		})
		require.NoError(t, err)
		require.That(t, q.State == "queued", id, q)
	}

	var fullBytes int64
	_, ok := askActor(t.Context(), f.h, func() bool {
		fullBytes = f.h.routes.queue.bytes
		require.That(t, f.h.routes.queue.len() == maxQueuedInputs && f.s.queueMemory.Load() == fullBytes)
		return true
	})
	require.That(t, ok)

	// 9th submission must be rejected with queue_limit without perturbing accounting.
	_, err = f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "q9", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "overflow",
	})
	require.That(t, err != nil && wireErr(err).Reason == "queue_limit", err)
	require.That(t, f.s.queueMemory.Load() == fullBytes)

	// Settle active turn -> q1 enters CheckNext preflight while 7 items remain in queue.
	armed.Store(true)
	f.settleTurn(t, "run")
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("q1 did not enter CheckNext")
	}

	// While q1 is in preflight, q9 must STILL be rejected (headroom protects q1's slot)
	// and routePresentation must withhold "next".
	_, ok = askActor(t.Context(), f.h, func() bool {
		_, intents := f.h.routePresentation()
		require.That(t, !slices.Contains(intents, "next"), intents)
		return true
	})
	require.That(t, ok)
	_, err = f.submitAs(t, f.p1, proto.SubmitParams{
		OperationID: "q9", RouteID: f.routes["model-a"].RouteID,
		ExpectedSelectionVersion: &v1, Intent: "next", Text: "steal-slot",
	})
	require.That(t, err != nil && wireErr(err).Reason == "queue_limit", err)

	// CheckNext returns ErrBusy -> q1 safely returns to head of all 8 queued inputs.
	unblock()
	waitQueueCondition(t, f.h, "q1 requeued at head with full 8 items", func() bool {
		return f.h.routes.sending == nil && f.h.routes.queue.len() == maxQueuedInputs && f.h.routes.queue.head().op.ID == "q1"
	})
	require.That(t, f.s.queueMemory.Load() == fullBytes && f.d.Counts().NativeSends == 1)

	// Failed cancel keeps exact bytes; successful cancel deducts exact bytes; teardown zeros global.
	f.ledger.set(&reviewFaultLedger{routeLedger: f.ledger.base, id: "q2", state: "cancelled"})
	_, ok = askActor(t.Context(), f.h, func() bool {
		f.h.routes.paused = true
		f.h.clearPreflightRetry()
		q2Bytes := f.h.routes.queue.find("q2").bytes
		_, err := f.h.cancelRoute("q2")
		require.That(t, err != nil && f.h.routes.queue.bytes == fullBytes && f.s.queueMemory.Load() == fullBytes)
		res, err := f.h.cancelRoute("q2")
		require.NoError(t, err)
		require.That(t, res.(proto.OperationStatus).State == "cancelled")
		require.That(t, f.h.routes.queue.bytes == fullBytes-q2Bytes && f.s.queueMemory.Load() == fullBytes-q2Bytes)
		return true
	})
	f.ledger.reset()
	require.That(t, ok)

	// Shut down server and confirm teardown releases all remaining queue memory cleanly to 0.
	f.s.cancel()
	f.s.wg.Wait()
	require.That(t, f.s.queueMemory.Load() == 0, f.s.queueMemory.Load())
}
