//go:build linux

package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func newCatalogActor(t *testing.T, live driver.Driver, others ...driver.Instance) *exitFixture {
	t.Helper()
	ctx := t.Context()
	reg, err := driver.NewRegistry(append(others, driver.Instance{ID: "worker", Kind: "pi", Driver: live, Health: driver.Ready})...)
	require.NoError(t, err)
	idx, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	t.Cleanup(func() { _ = idx.Close() })
	s := &Server{ctx: ctx, backends: reg, index: idx, ledger: idx, scanner: catalog.NewScanner(reg, idx, nil),
		handles: map[string]*handle{}, files: map[string]*handle{}, byLogical: map[string]*handle{}}
	cwd := t.TempDir()
	h := newHandle(s, filepath.Join(cwd, "saved.jsonl"), cwd)
	require.NoError(t, os.WriteFile(h.file, nil, 0600))
	f := &exitFixture{t: t, h: h, p: &peer{s: s, ctx: ctx, out: make(chan outgoing, 16)}}
	w, err := h.routes.controller.Open(ctx, reg, "worker", driver.OpenRequest{Epoch: 1, CWD: cwd})
	require.NoError(t, err)
	h.routes.writer, h.routes.writerInstance, h.routes.epoch = w, "worker", 1
	t.Cleanup(func() {
		if f.running {
			s.wg.Wait()
		} else {
			close(h.done)
			h.endRoutes()
			h.ops.Wait()
		}
	})
	row, _, err := idx.Observe(ctx, "worker", driver.Metadata{Key: w.Source().Key, CWD: cwd})
	require.NoError(t, err)
	h.logicalID, h.source, h.phase = row.ID, "worker", proto.PhaseLive
	h.nativeRef, err = idx.NativeRef(ctx, row.ID)
	require.NoError(t, err)
	h.state.ID, h.availability = h.nativeRef.Key.ID, h.nativeRef.Availability
	h.routes.presentation.read = evidenceLoading // keep unrelated presentation reads off the mailbox
	h.watchRoute(w)
	nextCodexPost(t, h)() // IdentityReady
	return f
}

func TestIneligibleDirectInputSkipsModelResolution(t *testing.T) {
	d := drivertest.New(drivertest.Config{Kind: "pi"})
	f := newCatalogActor(t, d)
	h := f.h
	h.file = ""
	h.routes.turns = map[string][]catalog.Operation{"turn": {{ID: "active"}}}
	v := &proto.SubmitParams{OperationID: "fresh", RouteID: "uncached", Text: "no write"}
	// An incapable active writer rejects even an uncached target as busy.
	err := h.submitInput(f.p, sessionCall{submit: v}, nil)
	require.That(t, err == driver.ErrBusy, err)
	h.routes.turns = nil
	v.Text = ""
	err = h.submitInput(f.p, sessionCall{submit: v}, nil)
	require.That(t, err != nil && wireErr(err).Code == proto.CodeBadRequest, err)
	require.That(t, d.Counts().NativeSends == 0 && h.routes.sending == nil, d.Counts())
}

type rejectingRequestDriver struct{ *drivertest.Fake }
type rejectingRequestBinding struct{ driver.Binding }

func (d *rejectingRequestDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.Fake.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	return rejectingRequestBinding{b}, nil
}

func (b rejectingRequestBinding) StartRequest(ctx context.Context, in driver.Input, written chan<- struct{}) (driver.RequestSubmission, error) {
	r, err := b.Binding.(driver.WriteBarrier).SendWritten(ctx, in, written)
	if r.State == driver.Rejected {
		return driver.RequestSubmission{State: driver.RequestRejected}, err
	}
	return driver.RequestSubmission{}, err
}

func TestRepeatedCloseDuringRequestReceiptRetry(t *testing.T) {
	ctx := t.Context()
	d := &rejectingRequestDriver{drivertest.New(drivertest.Config{Kind: "pi",
		RouteModels: []driver.RouteModel{{Model: driver.Model{ID: "m"}, Images: true}}})}
	h := newCatalogActor(t, d).h
	h.file = ""
	r, idx := &h.routes, h.s.index
	op, _, err := idx.RegisterOperation(ctx, catalog.Operation{
		ID: "interrupted", LogicalID: h.logicalID, Route: "route", Intent: "next",
	}, []byte("once"))
	require.NoError(t, err)
	replies := 0
	j := &routeInput{op: op, member: h.nativeRef, route: proto.ModelRoute{Model: "m"},
		v: proto.SubmitParams{Text: "once", Images: []view.Image{{MimeType: "image/png", Data: "YQ=="}}}}
	j.reply = func(any, error) { replies++ }
	r.sending = j
	sent, release := make(chan struct{}), make(chan struct{})
	d.Plan(op.ID, drivertest.Script{AfterWrite: drivertest.Gate{Entered: sent, Release: release}, Reject: driver.ErrBusy})
	h.writeBound(j, r.writer)
	select {
	case <-sent:
	case <-time.After(3 * time.Second):
		t.Fatal("request not dispatched")
	}

	retained := j.v.Text != "" || j.v.Images != nil
	// The first close committed writer_closed but lost both the response
	// and the readback. Only its ledger retry owns the send now.
	h.s.ledger = &admissionFault{routeLedger: idx, id: op.ID, to: "unknown", commitLost: true}
	restore := interruptReceiptRead(t, h)
	err = h.prepareRouteClose(true, nil)
	restore()
	require.That(t, err != nil && j.op.State == "send_attempting" && r.terminalDebt.pending(op.ID, persistInterrupted), err, j.op)
	saved, err := idx.Operation(ctx, op.ID)
	require.That(t, err == nil && saved.State == "unknown" && saved.Reason == "writer_closed", saved, err)
	require.That(t, r.sending == j && !r.hasRequest(op.ID) && j.v.Text == "" && replies == 1)
	close(release)
	callback := nextCodexPost(t, h)
	out, ok := r.writer.RequestOutcome(op.ID)
	require.That(t, ok && out.State == driver.Rejected, out)

	// Force close again before the actor sees the queued rejection.
	err = h.prepareRouteClose(true, nil)
	require.That(t, err == catalog.ErrUnresolved && r.terminalDebt.pending(op.ID, persistInterrupted), err)
	callback()
	h.retryTerminal()
	saved, err = idx.Operation(ctx, op.ID)
	require.That(t, err == nil && saved.State == "unknown" && saved.Reason == "writer_closed" && !saved.NotDelivered, saved, err)
	require.That(t, r.sending == nil && !r.hasDebt(), "interrupted retry did not settle", r.terminalDebt)
	require.That(t, d.Counts().NativeSends == 1 && replies == 1, d.Counts(), replies)
	writes := d.Dispatches()
	require.That(t, len(writes) == 1 && writes[0].OperationID == op.ID && writes[0].Text == "once", writes)
	require.That(t, len(writes[0].Images) == 1 && writes[0].Images[0] == (driver.Image{MIMEType: "image/png", Data: "YQ=="}))
	require.That(t, !retained, "actor retained the prompt or images while waiting for the receipt")
}

func TestStableHistoryOvertakesReceipt(t *testing.T) {
	for _, when := range []string{"reading", "applied", "before-ack", "other-turn"} {
		t.Run(when, func(t *testing.T) {
			ctx := t.Context()
			d := &streamBenchDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi"})}
			h := newCatalogActor(t, d).h
			h.file = ""
			r := &h.routes
			op, _, err := h.s.index.RegisterOperation(ctx, catalog.Operation{
				ID: "fast", LogicalID: h.logicalID, Route: "route", Intent: "next",
			}, []byte("once"))
			require.NoError(t, err)
			op, err = h.s.index.AdvanceOperation(ctx, op.ID, "registered", "send_attempting", "", "")
			require.NoError(t, err)
			j := &routeInput{op: op, member: h.nativeRef, dispatch: dispatchAwaitReceipt}
			r.sending = j
			ack, err := r.writer.Send(ctx, driver.Input{OperationID: op.ID, Text: "once"})
			require.NoError(t, err)
			nextCodexPost(t, h)() // TurnStarted
			require.NoError(t, d.AppendAssistant(h.nativeRef.Key, ack.TurnID, "assistant", "answer"))
			if when != "before-ack" {
				InstallReviewFault(h.s, op.ID, "accepted")
				h.finishBound(j, r.writer, ack, nil)
				require.That(t, r.acceptedDebt != nil)
			}
			ev := driver.Event{Kind: driver.HistoryStable, TurnID: ack.TurnID, ItemID: "assistant"}
			if when == "other-turn" {
				ev.TurnID, ev.ItemID = "previous", "missing"
			}
			require.NoError(t, d.Emit(d.binding, ev))
			nextCodexPost(t, h)() // HistoryStable starts a real read, not a queued one.
			require.That(t, r.history.reading && r.history.next == "")
			apply := nextCodexPost(t, h)
			if when == "other-turn" {
				// A previous turn's unfinished read does not supersede this ACK.
				h.retryAccepted()
				require.That(t, r.history.next == ack.MessageID && ack.MessageID != "", r.history.next)
				apply()
				nextCodexPost(t, h)()
				require.That(t, r.tail == ack.MessageID && !r.history.active(), r.tail)
				return
			}
			if when != "reading" {
				apply()
				require.That(t, r.tail == "assistant", r.tail)
			}
			if when == "before-ack" {
				h.finishBound(j, r.writer, ack, nil)
			} else {
				h.retryAccepted()
			}
			if when == "reading" {
				apply()
			}
			require.That(t, r.acceptedDebt == nil && len(r.turns[ack.TurnID]) == 1)
			require.That(t, r.tail == "assistant" && !r.history.active() && r.history.next == "", "ACK started a backwards read", r.tail, ack.MessageID, r.history)
			require.That(t, d.Counts().HistoryReads == 1 && d.Counts().NativeSends == 1, d.Counts())
		})
	}
}

type retryCatalogDriver struct {
	*drivertest.Fake
	first driver.Binding
}

type retryCatalogBinding struct {
	driver.Binding
	driver.LiveCatalog
	closed bool
}

func (*retryCatalogDriver) ExecutionPolicy() driver.ExecutionPolicy {
	return driver.ExecutionPolicy{
		EOF: driver.FencedReleaseOnEOF, FenceCleanupFailure: true,
	}
}

func (d *retryCatalogDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.Fake.Open(ctx, req)
	if err != nil || req.Resume != nil {
		return b, err
	}
	d.first = b
	return &retryCatalogBinding{Binding: b, LiveCatalog: b.(driver.LiveCatalog)}, nil
}

func (*retryCatalogBinding) CheckNext(context.Context) error { return driver.ErrBusy }
func (b *retryCatalogBinding) Close() error {
	if err := b.Binding.Close(); err != nil || b.closed {
		return err
	}
	b.closed = true
	return driver.ErrUnconfirmedExit
}

type shutdownDraft struct {
	driver.DraftStore
	inspected bool
}

func (s *shutdownDraft) InspectDraft(context.Context, driver.NativeKey, string) (driver.Metadata, bool, error) {
	s.inspected = true
	return driver.Metadata{}, false, driver.ErrHistory
}

func TestShutdownJoinsUncleanRelease(t *testing.T) {
	d := &retryCatalogDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi"})}
	h := newCatalogActor(t, d).h
	store := &shutdownDraft{}
	h.creation = &sessionCreation{op: "draft", instance: h.source, key: h.nativeRef.Key, cwd: h.state.Cwd, store: store}
	// Closing the actor can overtake the post that applies this release.
	require.That(t, h.releaseRoute(h.routes.writer) == driver.ErrUnconfirmedExit)
	h.endRoutes()
	require.That(t, !store.inspected && d.Counts().Writers == 0, "repeated Close authorized private draft work")
}

func TestPiExitFencesUnsettledDispatch(t *testing.T) {
	ctx := t.Context()
	d := &retryCatalogDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi", Models: []driver.Model{{Provider: "p", ID: "m"}}})}
	f := newCatalogActor(t, d)
	h, r := f.h, &f.h.routes
	h.file = "" // Saved logical member without a primary file alias.
	dir, err := h.s.catalogFor(ctx, catalogQuery{cwd: h.state.Cwd, only: h.source, live: r.writer})
	require.NoError(t, err)
	op, _, err := h.s.index.RegisterOperation(ctx, catalog.Operation{
		ID: "sent", LogicalID: h.logicalID, Route: dir.rows[0].RouteID, Intent: "next",
	}, []byte("once"))
	require.NoError(t, err)
	j := &routeInput{op: op, member: h.nativeRef, route: dir.rows[0], v: proto.SubmitParams{Text: "once"}}
	replies := 0
	j.reply = func(any, error) { replies++ }
	r.sending = j
	d.Plan(op.ID, drivertest.Script{AfterWrite: drivertest.Gate{Err: driver.ErrClosed}})
	h.writeBound(j, r.writer)
	receipt := nextCodexPost(t, h) // Delay the send result until after detach.
	InstallReviewFault(h.s, op.ID, "unknown")
	require.NoError(t, d.first.Close())
	nextCodexPost(t, h)() // EOF: writer_closed cannot be recorded.
	nextCodexPost(t, h)() // Reaped with ErrUnconfirmedExit.
	receipt()

	saved, err := h.s.index.Operation(ctx, op.ID)
	require.NoError(t, err)
	require.That(t, r.writer == nil && r.sending == j && saved.State == "send_attempting", saved)
	err = h.submitInput(f.p, sessionCall{submit: &proto.SubmitParams{
		OperationID: "fresh", Text: "fresh", RouteID: dir.rows[0].RouteID,
	}}, nil)
	require.That(t, err != nil && wireErr(err).Reason == "binding_closing", err)
	require.That(t, r.cleanupFenced && r.sending == j && d.Counts().NativeSends == 1, d.Counts())

	// The lost writer can't complete the send. Retry only the ledger, even
	// across a second transient failure, and never lift the storage fence.
	InstallReviewFault(h.s, op.ID, "unknown")
	h.retryTerminal()
	require.That(t, r.sending == j && r.terminalDebt != nil && replies == 1, "missing writer_closed retry", replies)
	h.retryTerminal()
	saved, err = h.s.index.Operation(ctx, op.ID)
	require.NoError(t, err)
	require.That(t, saved.State == "unknown" && saved.Reason == "writer_closed" && !saved.NotDelivered, saved)
	require.That(t, r.sending == nil && !r.hasDebt() && r.cleanupFenced && d.Counts().NativeSends == 1 && replies == 1, d.Counts(), replies)
}

func TestPiFreshSubmissionAfterBusyAndWriterExit(t *testing.T) {
	ctx := t.Context()
	d := &retryCatalogDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi", Models: []driver.Model{{Provider: "p", ID: "m"}}})}
	h := newCatalogActor(t, d).h
	r, idx := &h.routes, h.s.index
	dir, err := h.s.catalogFor(ctx, catalogQuery{cwd: h.state.Cwd, only: h.source, live: r.writer})
	require.NoError(t, err)
	require.That(t, len(dir.rows) == 1, dir.rows)
	newInput := func(id string) *routeInput {
		route := dir.rows[0]
		return &routeInput{
			op:     catalog.Operation{ID: id, LogicalID: h.logicalID, Route: route.RouteID, Intent: "next"},
			member: h.nativeRef, route: route, v: proto.SubmitParams{Text: "once"},
		}
	}
	j := newInput("busy")
	require.NoError(t, h.registerInput(ctx, j, []byte("once")))
	require.That(t, r.preparing(j), j.op)
	nextCodexPost(t, h)() // initial model check
	nextCodexPost(t, h)() // busy preflight
	failed, err := idx.Operation(ctx, j.op.ID)
	require.NoError(t, err)
	require.That(t, r.sending == nil && failed.State == "failed" && failed.Reason == "writer_busy", failed)

	// Hold a fresh submission's directory result until after writer replacement.
	stale := newInput("stale")
	require.NoError(t, h.registerInput(ctx, stale, []byte("once")))
	old := nextCodexPost(t, h)
	require.That(t, r.preparing(stale), stale.op)
	require.NoError(t, d.first.Close())
	nextCodexPost(t, h)() // EOF
	nextCodexPost(t, h)() // release confirmed after ErrUnconfirmedExit
	require.That(t, r.writer == nil && !r.cleanupFenced && r.sending == nil && d.Counts().NativeSends == 0, d.Counts())
	interrupted, err := idx.Operation(ctx, stale.op.ID)
	require.NoError(t, err)
	require.That(t, interrupted.State == "failed" && interrupted.Reason == "writer_closed", interrupted)
	j = newInput("replacement")
	accepted, ack := make(chan struct{}, 1), make(chan struct{})
	d.Plan(j.op.ID, drivertest.Script{AfterAccept: drivertest.Gate{Entered: accepted, Release: ack}})
	require.NoError(t, h.registerInput(ctx, j, []byte("once")))
	for r.preparing(j) {
		nextCodexPost(t, h)()
	}
	require.That(t, r.epoch == 2 && r.sending == j && j.dispatch == dispatchAwaitReceipt && j.op.State == "send_attempting", j.op)
	waitIndexedTitle(t, accepted, 3*time.Second, "replacement did not accept input")
	old()
	close(ack)
	require.That(t, r.sending == j && j.op.State == "send_attempting", "stale directory settled replacement", j.op)
	for r.sending == j {
		nextCodexPost(t, h)() // real ACK, possibly preceded by TurnStarted
	}
	op, err := idx.Operation(ctx, j.op.ID)
	require.NoError(t, err)
	require.That(t, op.State == "accepted" && op.Receipt == "turn-1" && d.Counts().NativeSends == 1, op, d.Counts())
}

type heldCatalog struct {
	*executionFake
	entered, release chan struct{}
}

func (d *heldCatalog) Models(ctx context.Context, cwd string) ([]driver.RouteModel, error) {
	close(d.entered)
	select {
	case <-d.release:
		return d.executionFake.Models(ctx, cwd)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestAutomaticReleaseParksRequestsWithoutBackendPolicy(t *testing.T) {
	f := newCatalogActor(t, drivertest.New(drivertest.Config{Kind: "pi"}))
	h := f.h
	h.confirmNeutralIdle()
	f.event(f.callback())
	require.That(t, h.routes.releasing(h.routes.writer), "idle writer did not begin release")
	var order []int
	for i := range 2 {
		f.request(uint64(i+1), 1, problem(proto.CodeNotFound, "gone"), func() {
			require.That(t, h.routes.writer == nil && h.phase == proto.PhaseCold, "request ran against closing writer")
			order = append(order, i)
		})
	}
	require.That(t, len(order) == 0)
	f.exited()
	require.That(t, len(order) == 2 && order[0] == 0 && order[1] == 1, order)
}

func TestPiCatalogReplyAfterRetirement(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	slow := &heldCatalog{
		executionFake: &executionFake{
			Fake:   drivertest.New(drivertest.Config{Kind: "pi"}),
			policy: driver.ExecutionPolicy{RetireUnwatched: true},
		},
		entered: entered,
		release: release,
	}
	f := newCatalogActor(t, slow)
	h := f.h
	h.s.cfg.ColdGrace = time.Hour
	origW := h.routes.writer
	t.Cleanup(func() { _ = origW.Close() })
	h.routes.writer, h.routes.writerInstance, h.phase = nil, "", proto.PhaseCold
	f.start()
	params := marshal(proto.SessionRef{Session: h.id})
	require.NoError(t, h.s.dispatchSession(f.p, proto.Frame{ID: 1, Method: proto.MethodSessionModels, Params: params}))
	waitIndexedTitle(t, entered, 3*time.Second, "no catalog probe")
	require.That(t, h.post(func() { h.retire("closed") }))
	waitIndexedTitle(t, h.done, 3*time.Second, "unwatched handle did not retire")
	close(release)
	require.NoError(t, origW.Close())
	h.ops.Wait()
	replies := f.replies()
	require.That(t, h.retired && f.p.ctx.Err() == nil, replies)
	require.That(t, len(replies) == 1 && replies[1] != nil && replies[1].Code == proto.CodeNotFound, "missing session closed reply", replies)
}

// The first resume returns a binding with no verified identity and an
// outstanding Close. The actor drives each retry before the next assertion.
type partialResumeDriver struct {
	*drivertest.Fake
	policy  driver.ExecutionPolicy
	binding *partialResumeBinding
}

func (d *partialResumeDriver) ExecutionPolicy() driver.ExecutionPolicy { return d.policy }

type partialResumeBinding struct {
	driver.Binding
	driver.LiveCatalog
	driver.IdleChecker
	closeErr error
	closes   int
	probes   int
}

func (b *partialResumeBinding) LiveModels(ctx context.Context, list *driver.ModelList) ([]driver.RouteModel, error) {
	b.probes++
	return b.LiveCatalog.LiveModels(ctx, list)
}

func (b *partialResumeBinding) ConfirmIdle(ctx context.Context) (bool, error) {
	b.probes++
	return b.IdleChecker.ConfirmIdle(ctx)
}

func (b *partialResumeBinding) Source() driver.Source {
	return driver.Source{Epoch: b.Binding.Source().Epoch}
}

func (b *partialResumeBinding) Close() error {
	b.closes++
	if driver.BindingReleased(b.closeErr) {
		if err := b.Binding.Close(); err != nil {
			return err
		}
	}
	return b.closeErr
}

func (d *partialResumeDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.Fake.Open(ctx, req)
	if err != nil || req.Resume == nil || d.binding != nil {
		return b, err
	}
	d.binding = &partialResumeBinding{
		Binding: b, LiveCatalog: b.(driver.LiveCatalog), IdleChecker: b.(driver.IdleChecker),
		closeErr: driver.ErrUnavailable,
	}
	return d.binding, errors.Join(driver.ErrHistory, d.binding.Close())
}

func failFirstResume(t *testing.T, policy driver.ExecutionPolicy, draft *shutdownDraft) (*exitFixture, *partialResumeDriver) {
	t.Helper()
	d := &partialResumeDriver{
		Fake:   drivertest.New(drivertest.Config{Kind: "pi", Models: []driver.Model{{Provider: "p", ID: "m"}}}),
		policy: policy,
	}
	f := newCatalogActor(t, d)
	h, r := f.h, &f.h.routes
	h.file = ""
	require.NoError(t, r.writer.Close())
	nextCodexPost(t, h)() // EOF
	if policy.EOF == driver.FencedReleaseOnEOF {
		nextCodexPost(t, h)() // fenced release callback
	}
	r.detachWriter()
	r.cleanupFenced = false
	h.phase, h.failure = proto.PhaseCold, ""
	if draft != nil {
		h.creation = &sessionCreation{op: "draft", instance: h.source, key: h.nativeRef.Key, cwd: h.state.Cwd, store: draft}
	}
	var openErr error
	h.openRouteWriter(h.nativeRef, func(err error) { openErr = err })
	nextCodexPost(t, h)()
	require.That(t, errors.Is(openErr, driver.ErrHistory), openErr)
	w := r.writer
	require.That(t, w != nil && w.Source().Key.ID == "" && r.cleanupOnly && r.writeFenced() && h.phase == proto.PhaseCold,
		"failed resume did not fence actor", w != nil, r.cleanupFenced, h.phase)
	require.That(t, !w.CanLiveModels() && !w.CanConfirmIdle() && d.binding.closes == 1, "failed resume exposed live capabilities or retried cleanup")
	require.That(t, h.snapshot.Meta.BindingEpoch == r.epoch && h.snapshot.Meta.Actions == (proto.SessionActions{}),
		"stale actions after failed resume", h.snapshot.Meta.BindingEpoch, r.epoch, h.snapshot.Meta.Actions)
	return f, d
}

func TestFailedResumePartialCleanupFencesAndRecovers(t *testing.T) {
	for _, tc := range []struct {
		name       string
		policy     driver.ExecutionPolicy
		releaseErr error
		wantForce  string
	}{
		{name: "clean_retry"},
		{
			name:       "unconfirmed_exit_retry",
			policy:     driver.ExecutionPolicy{EOF: driver.FencedReleaseOnEOF, FenceCleanupFailure: true},
			releaseErr: driver.ErrUnconfirmedExit,
			wantForce:  "cleanup_pending",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, d := failFirstResume(t, tc.policy, nil)
			h, r := f.h, &f.h.routes
			w := r.writer
			keyB := h.nativeRef.Key
			keyB.ID = "other-session-on-same-instance"
			require.That(t, h.s.blockedRouteWriter("worker", driver.NativeKey{}), "creation bypassed cleanup")
			require.That(t, h.s.blockedRouteWriter("worker", keyB), "other handle bypassed cleanup")
			require.That(t, !h.s.blockedRouteWriter("other", keyB), "unrelated instance blocked")

			// Model discovery stays read-only and uses the cold catalog.
			h.routeRequest(f.p, testSessionCall(t, proto.Frame{ID: 5, Method: proto.MethodSessionModels, Params: marshal(proto.SessionRef{Session: h.id})}))
			nextCodexPost(t, h)()
			models, replied := f.replies()[5]
			require.That(t, replied && models == nil && len(r.catalog) == 1, "cold models unavailable", models)
			routeID := r.catalog[0].RouteID

			// Original handle fence: failed binding is only for Close retries.
			err := h.submitInput(f.p, sessionCall{submit: &proto.SubmitParams{
				OperationID: "blocked-submit", RouteID: routeID, Text: "blocked",
			}}, nil)
			require.That(t, err != nil && wireErr(err).Reason == "binding_closing", err)
			_, err = h.nativeOwner(f.p, false)
			require.That(t, err != nil && wireErr(err).Reason == "binding_closing", err)
			_, ok := r.reserveResume("worker")
			require.That(t, !ok, "reserved resume over cleanup-only writer")
			h.routeRequest(f.p, testSessionCall(t, proto.Frame{ID: 1, Method: proto.MethodSessionAbort, Params: marshal(proto.SessionRef{Session: h.id})}))
			h.confirmRouteClose(f.p, proto.Frame{ID: 2})
			replies := f.replies()
			require.That(t, replies[1] != nil && replies[1].Reason == "binding_closing", "abort used failed binding", replies)
			require.That(t, replies[2] != nil && replies[2].Code == proto.CodeBusy, "normal close did not reject failed binding", replies)
			require.That(t, d.binding.probes == 0 && d.Counts().Stops == 0 && d.Counts().NativeSends == 0, d.binding.probes, d.Counts())

			// First force-close retry still fails cleanup: fence remains across both handles.
			h.routeRequest(f.p, testSessionCall(t, proto.Frame{ID: 3, Method: proto.MethodSessionClose, Params: marshal(proto.SessionCloseParams{Session: h.id, Force: true})}))
			nextCodexPost(t, h)()
			replies = f.replies()
			require.That(t, replies[3] != nil && replies[3].Reason == "cleanup_pending", replies)
			require.That(t, r.writer == w && r.cleanupFenced && h.s.blockedRouteWriter("worker", keyB), "failed retry dropped fence")

			// Allow Close to release with the configured first release verdict.
			d.binding.closeErr = tc.releaseErr
			h.routeRequest(f.p, testSessionCall(t, proto.Frame{ID: 4, Method: proto.MethodSessionClose, Params: marshal(proto.SessionCloseParams{Session: h.id, Force: true})}))
			nextCodexPost(t, h)()
			replies = f.replies()
			if tc.wantForce == "" {
				reply, ok := replies[4]
				require.That(t, ok && reply == nil && h.phase == proto.PhaseCold, replies, h.phase)
			} else {
				require.That(t, replies[4] != nil && replies[4].Reason == tc.wantForce, replies)
			}
			// First release verdict stays sticky on repeated Close; fences clear for recovery.
			require.That(t, w.Close() == tc.releaseErr && d.binding.closes == 3, "release verdict or attempt count changed", d.binding.closes)
			require.That(t, r.writer == nil && !r.cleanupFenced && !r.writeFenced(), "original handle wedged after release", r.writer != nil, r.cleanupFenced)
			require.That(t, !h.s.blockedRouteWriter("worker", keyB) && !h.s.blockedRouteWriter("worker", driver.NativeKey{}), "other handles still blocked")

			// Original handle recovers and accepts a fresh submission on a replacement writer.
			require.NoError(t, h.submitInput(f.p, sessionCall{submit: &proto.SubmitParams{
				OperationID: "recovered", RouteID: routeID, Text: "after cleanup",
			}}, nil))
			for r.sending != nil {
				nextCodexPost(t, h)()
			}
			saved, err := h.s.index.Operation(t.Context(), "recovered")
			require.NoError(t, err)
			require.That(t, saved.State == "accepted" && h.phase == proto.PhaseLive && d.Counts().NativeSends == 1, saved, h.phase, d.Counts())
		})
	}

	// A failed resume binding must never authorize finalizing a private draft on force close or shutdown.
	for _, via := range []string{"force_close", "shutdown"} {
		t.Run("private_draft_"+via, func(t *testing.T) {
			store := &shutdownDraft{}
			f, d := failFirstResume(t, driver.ExecutionPolicy{}, store)
			h, r := f.h, &f.h.routes
			d.binding.closeErr = nil
			if via == "force_close" {
				var closeErr error
				h.releaseRouteWriter(releaseForce, func(err error) { closeErr = err })
				nextCodexPost(t, h)()
				require.NoError(t, closeErr)
				require.That(t, r.writer == nil && r.cleanupFenced && !h.finishPrivateDraft(), "draft fence dropped after failed-open release")
			} else {
				h.endRoutes()
			}
			require.That(t, !store.inspected && d.Counts().Writers == 0, "failed-open cleanup authorized private draft")
		})
	}
}
