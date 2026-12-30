package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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

type admissionDriver struct {
	*drivertest.Fake
	binding                    driver.Binding
	unkeyed                    bool
	models, checks             atomic.Int32
	liveErr, checkErr, openErr error
	catalogContext             func(context.Context) context.Context
	checkNext                  func(context.Context) error
	commandsRelease            <-chan struct{}
}

func (d *admissionDriver) ExecutionPolicy() driver.ExecutionPolicy {
	return driver.ExecutionPolicy{UnkeyedTurns: d.unkeyed, EOF: driver.ReleaseOnEOF}
}

func (d *admissionDriver) CatalogContext(ctx context.Context, _ driver.Model) context.Context {
	if d.catalogContext != nil {
		return d.catalogContext(ctx)
	}
	return ctx
}

func (d *admissionDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	if d.openErr != nil {
		return nil, d.openErr
	}
	b, err := d.Fake.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	d.binding = b
	return &admissionBinding{Binding: b, d: d}, nil
}

type admissionBinding struct {
	driver.Binding
	d *admissionDriver
}

func (b *admissionBinding) LiveModels(ctx context.Context, list *driver.ModelList) ([]driver.RouteModel, error) {
	b.d.models.Add(1)
	if b.d.liveErr != nil {
		return nil, b.d.liveErr
	}
	return b.Binding.(driver.LiveCatalog).LiveModels(ctx, list)
}

func (b *admissionBinding) Commands(ctx context.Context) ([]driver.Command, error) {
	select {
	case <-b.d.commandsRelease:
		return nil, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (b *admissionBinding) CheckNext(ctx context.Context) error {
	b.d.checks.Add(1)
	if b.d.checkNext != nil {
		return b.d.checkNext(ctx)
	}
	return b.d.checkErr
}

func (b *admissionBinding) ConfirmIdle(ctx context.Context) (bool, error) {
	return b.Binding.(driver.IdleChecker).ConfirmIdle(ctx)
}

func (b *admissionBinding) SendWritten(ctx context.Context, in driver.Input, written chan<- struct{}) (driver.Receipt, error) {
	if in.ConfirmSettings != nil {
		if err := in.ConfirmSettings(ctx, in.Thinking); err != nil {
			return driver.Receipt{State: driver.NotWritten}, err
		}
	}
	receipt, err := b.Binding.(driver.WriteBarrier).SendWritten(ctx, in, written)
	if b.d.unkeyed {
		receipt.TurnID = ""
	}
	return receipt, err
}

// Drive the actor mailbox explicitly so a second peer can submit between
// registration, preflight, the dispatch CAS and receipt publication.
type admissionFixture struct {
	t      *testing.T
	h      *handle
	d      *admissionDriver
	p1, p2 *peer
	routes map[string]proto.ModelRoute
}

func newAdmissionFixture(t *testing.T) *admissionFixture {
	t.Helper()
	return newConfiguredAdmissionFixture(t, driver.Capabilities{Steer: true}, false)
}

func newConfiguredAdmissionFixture(t *testing.T, caps driver.Capabilities, unkeyed bool) *admissionFixture {
	t.Helper()
	ctx := t.Context()
	cwd := t.TempDir()
	tiers := map[string]string{"normal": "normal", "fast": "fast", "ultrafast": "ultrafast"}
	models := []driver.RouteModel{
		{Model: driver.Model{Provider: "prov", ID: "model-a"}, Thinking: []string{"low", "medium", "high"}, SpeedTiers: tiers, Images: true},
		{Model: driver.Model{Provider: "prov", ID: "model-b"}, Thinking: []string{"low", "medium", "high"}, SpeedTiers: tiers, Images: true},
		{Model: driver.Model{Provider: "prov", ID: "model-c"}, Thinking: []string{"low", "medium", "high"}, SpeedTiers: tiers, Images: true},
	}
	fake := drivertest.New(drivertest.Config{Kind: "fake", Namespace: "scope", RouteModels: models})
	key := fake.Seed("sess-1", cwd, "", nil)
	drv := &admissionDriver{Fake: fake, unkeyed: unkeyed}
	caps.SetThinking = true
	reg, err := driver.NewRegistry(driver.Instance{
		ID: "worker", Kind: "fake", Driver: drv, Health: driver.Ready, Capabilities: caps,
	})
	require.NoError(t, err)
	idx, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	s := &Server{
		ctx: ctx, backends: reg, index: idx, ledger: idx,
		scanner: catalog.NewScanner(reg, idx, nil),
		handles: map[string]*handle{}, files: map[string]*handle{}, byLogical: map[string]*handle{},
		opening: map[string]chan struct{}{}, peers: map[*peer]bool{},
		cfg: Config{ColdGrace: time.Hour},
	}
	t.Cleanup(func() { _ = idx.Close() })
	row, _, err := idx.Observe(ctx, "worker", driver.Metadata{Key: key, CWD: cwd})
	require.NoError(t, err)
	member, err := idx.NativeRef(ctx, row.ID)
	require.NoError(t, err)
	require.That(t, member.Present())
	dir, err := s.catalogFor(ctx, catalogQuery{cwd: cwd, only: "worker"})
	require.NoError(t, err)
	byModel := make(map[string]proto.ModelRoute, len(dir.rows))
	for _, r := range dir.rows {
		byModel[r.Model] = r
	}

	h := newHandle(s, "", cwd)
	h.logicalID, h.source, h.availability = row.ID, "worker", "available"
	h.nativeRef = member
	h.state.ID = key.ID
	h.routes.catalog = dir.rows
	h.routes.presentation.read = evidenceLoading // keep unrelated presentation reads off the mailbox
	h.routes.presentation.verdict = evidenceAllowed
	w, err := h.routes.controller.Open(ctx, reg, "worker", driver.OpenRequest{Epoch: 1, CWD: cwd, Resume: &key})
	require.NoError(t, err)
	h.routes.writer, h.routes.writerInstance, h.routes.epoch = w, "worker", 1
	h.phase = proto.PhaseLive
	h.watchRoute(w)
	t.Cleanup(func() {
		close(h.done)
		h.endRoutes()
		h.ops.Wait()
		s.wg.Wait()
		if c := drv.Counts(); c.Writers != 0 || c.MaxWriters != 1 {
			t.Errorf("writer leak or overlap: %+v", c)
		}
	})
	nextCodexPost(t, h)() // IdentityReady
	p1Ctx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	p1 := &peer{s: s, ctx: p1Ctx, cancel: cancel, device: "dev-1", out: make(chan outgoing, 128)}
	p2 := &peer{s: s, ctx: ctx, device: "dev-2", out: make(chan outgoing, 128)}
	return &admissionFixture{t: t, h: h, d: drv, p1: p1, p2: p2, routes: byModel}
}

func (f *admissionFixture) input(id string) proto.SubmitParams {
	return proto.SubmitParams{OperationID: id, RouteID: f.routes["model-a"].RouteID, Text: "message " + id, Thinking: "low", Speed: "normal"}
}

type admissionReply struct {
	status proto.OperationStatus
	err    error
	done   bool
}

func (f *admissionFixture) start(p *peer, v proto.SubmitParams) *admissionReply {
	f.t.Helper()
	r := new(admissionReply)
	err := f.h.submitInput(p, sessionCall{submit: &v}, func(a any, err error) {
		require.That(f.t, !r.done, "duplicate reply", v.OperationID)
		r.done, r.err = true, err
		if err == nil {
			r.status = a.(proto.OperationStatus)
		}
	})
	if err != nil {
		require.That(f.t, !r.done, "error after reply", v.OperationID)
		r.done, r.err = true, err
	}
	return r
}

func (f *admissionFixture) finish(r *admissionReply, state string) proto.OperationStatus {
	f.t.Helper()
	for !r.done {
		nextCodexPost(f.t, f.h)()
	}
	require.NoError(f.t, r.err)
	require.That(f.t, r.status.State == state, r.status, state)
	return r.status
}

func (f *admissionFixture) operation(id string) catalog.Operation {
	f.t.Helper()
	op, err := f.h.s.index.Operation(f.t.Context(), id)
	require.NoError(f.t, err)
	return op
}

func (f *admissionFixture) rejected(v proto.SubmitParams) error {
	f.t.Helper()
	r := f.start(f.p2, v)
	require.That(f.t, r.done && r.err != nil, "expected rejection before registration", v, r)
	_, err := f.h.s.index.Operation(f.t.Context(), v.OperationID)
	require.That(f.t, errors.Is(err, sql.ErrNoRows), v, err)
	return r.err
}

func (f *admissionFixture) settle(id string) {
	f.t.Helper()
	turn := f.operation(id).Receipt
	require.That(f.t, turn != "")
	require.NoError(f.t, f.d.Emit(f.d.binding, driver.Event{Kind: driver.TurnEnded, TurnID: turn, Outcome: driver.TurnCompleted}))
	for f.operation(id).State != "completed" {
		nextCodexPost(f.t, f.h)()
	}
}

func TestSubmitDuringLiveCommands(t *testing.T) {
	for _, stage := range []string{"before_submit", "during_preflight", "before_discovery"} {
		t.Run(stage, func(t *testing.T) {
			f := newConfiguredAdmissionFixture(t, driver.Capabilities{Commands: true}, false)
			h := f.h
			release := make(chan struct{})
			f.d.commandsRelease = release
			v := f.input("first")
			submit := sessionCall{Frame: proto.Frame{ID: 1, Method: proto.MethodSessionSubmit}, submit: &v}
			if stage == "before_discovery" {
				h.routes.catalog = nil
			} else {
				h.rememberModelDirectory(h.routes.catalog)
			}
			if stage == "during_preflight" {
				h.routeRequest(f.p1, submit)
				nextCodexPost(t, h)() // LiveModels done; actor has not consumed CheckNext.
			}
			require.NoError(t, h.routeCommands(f.p1, 2))
			if stage != "during_preflight" {
				h.routeRequest(f.p1, submit)
			}
			for len(f.p1.out) == 0 {
				nextCodexPost(t, h)()
			}
			reply := readPeerReply(t, f.p1, time.Second)
			require.That(t, reply.ID == 1 && reply.Error == nil, reply.Error)
			var status proto.OperationStatus
			require.NoError(t, json.Unmarshal(reply.Result, &status))
			require.That(t, status.State == "accepted" && f.d.Counts().NativeSends == 1 && h.inflight == 1, status, f.d.Counts())

			close(release)
			for h.inflight != 0 {
				nextCodexPost(t, h)()
			}
			listing := readPeerReply(t, f.p1, time.Second)
			require.That(t, listing.ID == 2 && listing.Error == nil && f.d.Counts().NativeSends == 1, listing, f.d.Counts())
		})
	}
}

// Replaying an admitted operation must work even when a different operation
// would be refused. Neither preflight nor write races leave deferred work.
func TestDirectAdmissionFences(t *testing.T) {
	f := newAdmissionFixture(t)
	v := f.input("first")
	r := f.start(f.p1, v)
	for _, stage := range []string{"model", "idle", "write"} {
		state := "registered"
		if stage == "write" {
			state = "send_attempting"
		}
		require.That(t, !r.done && f.operation(v.OperationID).State == state, stage)
		err := f.rejected(f.input(stage))
		require.That(t, errors.Is(err, driver.ErrBusy), stage, err)
		replay := f.start(f.p2, v)
		require.That(t, replay.done && replay.status.State == state, stage, replay)
		if stage != "write" {
			f.requirePendingFence()
			nextCodexPost(t, f.h)()
		}
	}
	f.finish(r, "accepted")
	f.settle("first")
	require.That(t, f.d.Counts().NativeSends == 1 && f.d.Counts().Stops == 0 && f.d.checks.Load() == 1 && f.d.models.Load() == 1, f.d.Counts())
	f.finish(f.start(f.p2, f.input("write")), "accepted")
	require.That(t, f.d.Counts().NativeSends == 2, f.d.Counts())
}

func (f *admissionFixture) requirePendingFence() {
	f.t.Helper()
	h := f.h
	pending := h.routes.sending
	h.routeRequestReady(f.p2, sessionCall{Frame: proto.Frame{ID: 42, Method: proto.MethodSessionAbort}})
	select {
	case msg := <-f.p2.out:
		var frame proto.Frame
		require.NoError(f.t, json.Unmarshal(msg.data, &frame))
		require.That(f.t, frame.ID == 42 && frame.Error != nil && frame.Error.Reason == "dispatch_pending", frame)
	default:
		f.t.Fatal("abort did not refuse pending dispatch")
	}
	err := h.prepareRouteClose(true, nil)
	require.That(f.t, err != nil && wireErr(err).Code == proto.CodeBusy && !h.routes.stopping && h.routes.sending == pending && f.d.Counts().Stops == 0, err, f.d.Counts())
}

func TestDirectPreflightFailure(t *testing.T) {
	t.Run("unsupported_thinking", func(t *testing.T) {
		f := newAdmissionFixture(t)
		v := f.input("stale-thinking")
		v.Thinking = "xhigh"
		// Only the cached route advertises this level.
		r := f.routes["model-a"]
		r.Thinking = []string{v.Thinking}
		f.h.routes.catalog = []proto.ModelRoute{r}
		got := f.finish(f.start(f.p1, v), "failed")
		require.That(t, f.d.models.Load() == 1 && f.d.Counts().NativeSends == 0, f.d.Counts())
		require.That(t, got.Reason == "unsupported_thinking", got)
	})
	for _, tc := range []struct {
		name        string
		live, check error
		reason      string
		lost        bool
	}{
		{"busy", nil, driver.ErrBusy, "writer_busy", false},
		{"check_error", nil, context.DeadlineExceeded, "writer_unavailable", false},
		{"check_identity", nil, driver.ErrHistory, "writer_unavailable", true},
		{"model_timeout", context.DeadlineExceeded, nil, "model_catalog_timeout", false},
		{"model_identity", driver.ErrHistory, nil, "model_catalog_unavailable", true},
		{"model_identity_closed", errors.Join(driver.ErrHistory, driver.ErrClosed), nil, "model_catalog_unavailable", true},
		{"model_identity_timeout", errors.Join(driver.ErrHistory, context.DeadlineExceeded), nil, "model_catalog_unavailable", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAdmissionFixture(t)
			f.d.liveErr, f.d.checkErr = tc.live, tc.check
			w := f.h.routes.writer
			v := f.input("failed")
			got := f.finish(f.start(f.p1, v), "failed")
			require.That(t, got.Reason == tc.reason, got)
			if tc.lost {
				for f.h.routes.writer != nil {
					nextCodexPost(t, f.h)()
				}
				require.That(t, f.d.Counts().Writers == 0, f.d.Counts())
			} else {
				require.That(t, f.h.routes.writer == w && !f.h.routes.closing())
			}
			replay := f.finish(f.start(f.p2, v), "failed")
			require.That(t, replay == got && f.d.Counts().NativeSends == 0 && f.d.models.Load() == 1 && f.h.routes.sending == nil, got, replay, f.d.Counts())
		})
	}
}

func TestDirectPreflightWriterReplacement(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "reopened"
		if fail {
			name = "open_error"
		}
		t.Run(name, func(t *testing.T) {
			f := newAdmissionFixture(t)
			h := f.h
			v := f.input("old")
			old := f.start(f.p1, v)
			stale := nextCodexPost(t, h) // live model result for epoch 1
			require.NoError(t, f.d.binding.Close())
			for h.routes.writer != nil || h.routes.closing() {
				nextCodexPost(t, h)()
			}
			got := f.finish(old, "failed")
			require.That(t, got.Reason == "writer_closed" && f.d.Counts().NativeSends == 0, got, f.d.Counts())
			if fail {
				f.d.openErr = driver.ErrClosed
			}
			next := f.start(f.p2, f.input("new"))
			require.That(t, h.routes.opening != "" && !next.done, next)
			f.requirePendingFence()
			require.That(t, errors.Is(f.rejected(f.input("overlap")), driver.ErrBusy))
			for h.routes.opening != "" {
				nextCodexPost(t, h)()
			}
			stale()
			if fail {
				st := f.finish(next, "failed")
				require.That(t, st.Reason == "writer_unavailable" && h.routes.writer == nil && f.d.Counts().NativeSends == 0, st, f.d.Counts())
			} else {
				f.finish(next, "accepted")
				require.That(t, h.routes.epoch == 2 && f.d.Counts().Opened == 2 && f.d.Counts().MaxWriters == 1 && f.d.Counts().NativeSends == 1, f.d.Counts())
				require.That(t, f.d.Dispatches()[0].OperationID == "new")
			}
			require.That(t, f.finish(f.start(f.p2, v), "failed") == got)
		})
	}
}

// Capture the actual callback before interrupting. Its late success or error
// must not advance a new preflight even on the very same writer and epoch.
func TestDirectStalePreflight(t *testing.T) {
	for _, stage := range []string{"models", "check", "check_error"} {
		t.Run(stage, func(t *testing.T) {
			f := newAdmissionFixture(t)
			h := f.h
			if stage == "check_error" {
				f.d.checkErr = context.Canceled
			}
			first := f.start(f.p1, f.input("old"))
			if stage != "models" {
				nextCodexPost(t, h)()
			}
			stale := nextCodexPost(t, h)
			require.NoError(t, h.interruptRouteOperations())
			require.That(t, f.finish(first, "failed").Reason == "writer_closed")
			f.d.checkErr = nil
			second := f.start(f.p2, f.input("new"))
			nextCodexPost(t, h)() // second check outstanding
			j := h.routes.sending
			require.That(t, j != nil && j.preflight != nil, "second preflight not active")
			attempt := j.preflight
			stale()
			require.That(t, h.routes.activePreflight(j, attempt) && h.routes.epoch == 1 && j.op.ID == "new" && j.op.State == "registered" && f.d.Counts().NativeSends == 0, j.op, f.d.Counts())
			nextCodexPost(t, h)()
			require.That(t, j.dispatch == dispatchAwaitReceipt && j.op.State == "send_attempting", j.op)
			f.finish(second, "accepted")
			require.That(t, f.d.Counts().Opened == 1 && f.d.Counts().NativeSends == 1 && f.d.Dispatches()[0].OperationID == "new", f.d.Counts())
		})
	}
}

func TestLiveCatalogContextSharesProbeBudget(t *testing.T) {
	f := newAdmissionFixture(t)
	bounded := make(chan bool, 1)
	f.d.catalogContext = func(ctx context.Context) context.Context {
		deadline, ok := ctx.Deadline()
		bounded <- ok && time.Until(deadline) <= selectedModelProbeBudget
		return ctx
	}
	f.finish(f.start(f.p1, f.input("bounded")), "accepted")
	select {
	case ok := <-bounded:
		require.That(t, ok, "live catalog preparation ran outside the probe budget")
	default:
		t.Fatal("live catalog preparation was skipped")
	}
	require.That(t, f.d.models.Load() == 1 && f.d.Counts().NativeSends == 1)
}

func TestLiveCatalogTimeoutBeforeLookup(t *testing.T) {
	f := newAdmissionFixture(t)
	f.d.catalogContext = func(ctx context.Context) context.Context {
		// Deliver an expired probe before the collector observes its deadline.
		expired, cancel := context.WithDeadline(ctx, time.Now())
		cancel()
		return expired
	}
	v := f.input("expired")
	got := f.finish(f.start(f.p1, v), "failed")
	require.That(t, got.NotDelivered && got.Reason == "model_catalog_timeout", got)
	require.That(t, f.finish(f.start(f.p2, v), "failed") == got)
	require.That(t, f.d.models.Load() == 0 && f.d.Counts().NativeSends == 0, f.d.Counts())
}

func TestDirectInterruptCancelsPreflight(t *testing.T) {
	for _, stage := range []string{"catalog_context", "check_next"} {
		t.Run(stage, func(t *testing.T) {
			f := newAdmissionFixture(t)
			entered := make(chan struct{})
			stopped := make(chan struct{})
			wait := func(ctx context.Context) { close(entered); <-ctx.Done(); close(stopped) }
			if stage == "check_next" {
				f.d.checkNext = func(ctx context.Context) error { wait(ctx); return ctx.Err() }
			} else {
				f.d.catalogContext = func(ctx context.Context) context.Context { wait(ctx); return ctx }
			}
			r := f.start(f.p1, f.input("cancel"))
			if stage == "check_next" {
				nextCodexPost(t, f.h)()
			}
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("preflight not started")
			}
			require.NoError(t, f.h.interruptRouteOperations())
			select {
			case <-stopped:
			case <-time.After(3 * time.Second):
				t.Fatal("preflight did not observe cancellation")
			}
			nextCodexPost(t, f.h)()
			require.That(t, f.finish(r, "failed").Reason == "writer_closed" && f.h.routes.sending == nil && f.d.Counts().NativeSends == 0, f.d.Counts())
			if stage == "catalog_context" {
				require.That(t, f.d.models.Load() == 0, "cancelled catalog context started a probe")
			}
		})
	}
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

func TestDirectRegistrationFailure(t *testing.T) {
	f := newAdmissionFixture(t)
	f.finish(f.start(f.p1, f.input("root")), "accepted")
	s := f.h.s
	fault := errors.New("sqlite busy")
	s.ledger = failingRegLedger{routeLedger: s.index, failID: "rollback", err: fault}
	require.That(t, errors.Is(f.rejected(f.input("rollback")), fault))
	require.That(t, f.h.routes.sending == nil && f.d.Counts().NativeSends == 1, f.d.Counts())

	v := f.input("lost")
	l := &reviewFaultLedger{routeLedger: s.index, id: v.OperationID, state: "registration_commit"}
	s.ledger = l
	st := f.finish(f.start(f.p1, v), "failed")
	require.That(t, l.failed.Load() && st.Reason == "dispatch_fenced" && f.operation("lost").Intent == "steer", st)
	s.ledger = s.index
	require.That(t, f.finish(f.start(f.p2, v), "failed") == st)
	require.That(t, f.h.routes.sending == nil && f.h.routes.runningInput() == "root" && f.d.Counts().NativeSends == 1, f.d.Counts())
	f.settle("root")
	require.That(t, f.finish(f.start(f.p2, v), "failed") == st && f.d.Counts().NativeSends == 1)
}

func TestDirectPermitConflict(t *testing.T) {
	f := newAdmissionFixture(t)
	v := f.input("fenced")
	reply := f.start(f.p1, v)
	nextCodexPost(t, f.h)() // models
	check := nextCodexPost(t, f.h)
	// A competing terminal CAS wins before the actor applies the idle result.
	winner, err := f.h.s.index.AdvanceOperation(t.Context(), v.OperationID, "registered", "failed", "", "writer_closed")
	require.NoError(t, err)
	check()
	require.That(t, f.finish(reply, "failed") == statusOf(winner))
	require.That(t, f.finish(f.start(f.p2, v), "failed") == statusOf(winner))
	require.That(t, f.d.Counts().NativeSends == 0 && !f.h.routes.inFlight() && !f.h.routes.hasDebt(), f.d.Counts())
}

// Only terminal persistence may be retried. A lost commit must be read
// back, not mistaken for permission to start another native operation.
type admissionFault struct {
	routeLedger
	id, to     string
	commitLost bool
	attempts   int
}

func (l *admissionFault) AdvanceOperation(ctx context.Context, id, from, to, receipt, reason string) (catalog.Operation, error) {
	if id == l.id && to == l.to {
		l.attempts++
		if l.attempts == 1 {
			if l.commitLost {
				if _, err := l.routeLedger.AdvanceOperation(ctx, id, from, to, receipt, reason); err != nil {
					return catalog.Operation{}, err
				}
			}
			return catalog.Operation{}, errors.New("injected ledger error")
		}
	}
	return l.routeLedger.AdvanceOperation(ctx, id, from, to, receipt, reason)
}

func TestDirectPreflightLedgerRecovery(t *testing.T) {
	for _, tc := range []struct {
		name, stage, to string
		committed       bool
	}{
		{"model_retry", "model", "failed", false},
		{"model_readback", "model", "failed", true},
		{"idle_retry", "idle", "failed", false},
		{"idle_readback", "idle", "failed", true},
		{"permit_failure", "permit", "send_attempting", false},
		{"permit_readback", "permit", "send_attempting", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAdmissionFixture(t)
			h := f.h
			l := &admissionFault{routeLedger: h.s.index, id: "interrupted", to: tc.to, commitLost: tc.committed}
			h.s.ledger = l
			v := f.input("interrupted")
			r := f.start(f.p1, v)
			if tc.stage != "model" {
				nextCodexPost(t, h)()
			}
			callback := nextCodexPost(t, h)
			reason := "writer_closed"
			attempts := 1
			if tc.stage == "permit" {
				callback()
				reason = "dispatch_fenced"
				require.That(t, f.finish(r, "failed").Reason == reason)
			} else {
				err := h.interruptRouteOperations()
				require.That(t, h.routes.sending == nil && l.attempts == 1)
				if tc.committed {
					require.NoError(t, err)
					require.That(t, h.routes.terminalDebt == nil && f.finish(r, "failed").Reason == reason)
				} else {
					require.That(t, err != nil && r.done && r.err != nil && h.routes.terminalDebt != nil && f.operation(v.OperationID).State == "registered", err, r)
					require.That(t, errors.Is(f.rejected(f.input("blocked")), catalog.ErrUnresolved))
					attempts = 2
				}
				callback() // stale preflight cannot send, reply again or clear the debt
				h.retryTerminal()
			}
			failed := f.operation(v.OperationID)
			require.That(t, failed.State == "failed" && failed.Reason == reason && l.attempts == attempts && h.routes.terminalDebt == nil && h.routes.sending == nil, failed, l.attempts)
			require.That(t, f.finish(f.start(f.p2, v), "failed") == statusOf(failed) && f.d.Counts().NativeSends == 0, f.d.Counts())
			f.finish(f.start(f.p2, f.input("blocked")), "accepted")
			require.That(t, f.d.Counts().NativeSends == 1 && f.d.Dispatches()[0].OperationID == "blocked", f.d.Counts())
		})
	}
}
