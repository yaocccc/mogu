//go:build linux

package daemon

import (
	"context"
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

func TestPiExitFencesUnsettledDispatch(t *testing.T) {
	ctx := t.Context()
	d := &retryCatalogDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi", Models: []driver.Model{{Provider: "p", ID: "m"}}})}
	f := newCatalogActor(t, d)
	h, r := f.h, &f.h.routes
	h.file = "" // Saved logical member without a primary file alias.
	dir, err := h.s.catalogFor(ctx, h.state.Cwd, h.source, r.writer, h.source)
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
	dir, err := h.s.catalogFor(ctx, h.state.Cwd, h.source, r.writer, h.source)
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
