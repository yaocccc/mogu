package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type terminalDriver struct {
	*drivertest.Fake
	done chan driver.RequestOutcome
}

func (d *terminalDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.Fake.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	return &terminalBinding{b, d.done}, nil
}

type terminalBinding struct {
	driver.Binding
	done chan driver.RequestOutcome
}

func (b *terminalBinding) StartRequest(ctx context.Context, in driver.Input, written chan<- struct{}) (driver.RequestSubmission, error) {
	defer close(written)
	if err := in.ConfirmSettings(ctx, "low"); err != nil {
		return driver.RequestSubmission{State: driver.RequestNotWritten}, err
	}
	if b.done == nil {
		return driver.RequestSubmission{State: driver.RequestNotWritten}, driver.ErrSettingsUnconfirmed
	}
	return driver.RequestSubmission{State: driver.RequestPending, Done: b.done}, nil
}

func TestRouteRequestInterruption(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"force", "drift", "drift-force"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			d := &terminalDriver{Fake: drivertest.New(drivertest.Config{Kind: "req"})}
			if mode == "force" {
				d.done = make(chan driver.RequestOutcome, 1)
			}
			reg, err := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "req", Driver: d, Health: driver.Ready,
				Capabilities: driver.Capabilities{RequireVerifiedSettings: true}})
			require.NoError(t, err)
			h := &handle{s: &Server{backends: reg}}
			w, err := h.routes.controller.Open(ctx, reg, "cx", driver.OpenRequest{Epoch: 1, CWD: t.TempDir()})
			require.NoError(t, err)
			defer w.Close()
			h.routes.writer, h.routes.epoch = w, 1
			op := displayAttempt(t, h, "one")
			idx, key := h.s.index, h.nativeRef.Key
			require.NoError(t, idx.FenceSettings(ctx, h.logicalID, key))
			j := &routeInput{op: op, member: h.nativeRef, dispatch: dispatchAwaitReceipt}
			h.routes.sending = j
			sub, startErr := w.StartRequestAdmitted(ctx, driver.Input{OperationID: op.ID,
				ConfirmSettings: func(ctx context.Context, thinking string) error {
					return idx.ConfirmSettings(ctx, h.logicalID, key, op.Route, thinking)
				}}, nil)
			if mode == "force" {
				require.NoError(t, startErr)
				j.dispatch = dispatchAwaitRequest
				d.done <- driver.RequestOutcome{State: driver.Rejected, Reason: "denied"}
				close(d.done)
			}
			if mode != "drift" {
				require.NoError(t, h.prepareRouteClose(true, nil))
			}
			h.handleRequestStarted(j, w, sub, startErr)
			got, err := idx.Operation(ctx, op.ID)
			require.NoError(t, err)
			if mode == "force" {
				require.That(t, got.State == "failed" && got.Reason == "denied", got)
				require.That(t, (<-sub.Done).State == driver.Rejected)
			} else {
				require.That(t, !idx.SettingsVerified(ctx, h.logicalID, key), "stale settings still authorized")
				require.That(t, got.State == "failed" && got.Reason == "settings_unconfirmed", got)
			}
		})
	}
}

func TestTerminalDebtIsNotALiveTurn(t *testing.T) {
	t.Parallel()
	h, op := codexDisplayAttempt(t, "write-failure")
	w := h.routes.writer
	InstallAcceptedWriteFailure(h.s)
	h.routes.history.reading = true // hold the unrelated history refresh
	h.routes.sending = &routeInput{op: op, member: h.nativeRef, dispatch: dispatchAwaitRequest}
	h.finishRequest(h.routes.sending, w, driver.RequestOutcome{State: driver.Accepted, Outcome: driver.TurnCompleted})
	require.That(t, h.routes.acceptedDebt != nil && !h.routes.acceptedFor(w, ""), "terminal debt authorized a live turn")
	require.NoError(t, h.interruptRouteOperations())
	row, err := h.s.index.Operation(t.Context(), op.ID)
	require.NoError(t, err)
	require.That(t, row.State == "completed" && row.Receipt == "" && h.routes.acceptedDebt == nil, row)
}

func TestDispatchPermitCommittedBeforeWriteError(t *testing.T) {
	t.Parallel()
	h, op := codexDisplayAttempt(t, "permit")
	// SQLite has committed send_attempting, but the caller saw a write error.
	op.State = "queued"
	j := &routeInput{op: op}
	h.routes.sending = j
	h.dispatchWriteFailed(j, errors.New("fixture commit error"))
	row, err := h.s.index.Operation(t.Context(), op.ID)
	require.NoError(t, err)
	require.That(t, row.State == "failed" && row.Reason == "dispatch_fenced", row)
	require.That(t, h.routes.paused && !h.routes.hasWork() && !h.routes.hasDebt(), "permit was reused or left pending")
}

func TestCancelledQueueCommitReadback(t *testing.T) {
	t.Parallel()
	h, active := codexDisplayAttempt(t, "active")
	h.routes.sending = nil
	op, _, err := h.s.index.RegisterOperation(t.Context(), catalog.Operation{
		ID: "waiting", LogicalID: active.LogicalID, Route: active.Route,
		Intent: "next", State: "queued",
	}, []byte("waiting"))
	require.NoError(t, err)
	j := &routeInput{op: op, bytes: 100, v: proto.SubmitParams{Text: "waiting"}}
	enqueueInputs(t, &h.routes.queue, j)
	h.notifyOperation(op)
	h.publish()

	// A rolled-back cancellation must leave the original body and budget intact.
	InstallReviewFault(h.s, op.ID, "cancelled")
	_, err = h.cancelRoute(op.ID)
	require.That(t, err != nil && h.routes.queue.bytes == j.bytes && h.s.queueMemory.Load() == j.bytes)
	before := h.snapshot.Meta
	// The commit succeeded, but the actor never received its result.
	saved, err := h.s.index.AdvanceOperation(t.Context(), op.ID, op.State, "cancelled", "", "")
	require.NoError(t, err)
	got, err := h.cancelRoute(op.ID)
	require.NoError(t, err)
	require.That(t, got == statusOf(saved) && h.routes.queue.len() == 0 && h.routes.queue.bytes == 0 && h.s.queueMemory.Load() == 0)
	require.That(t, len(h.snapshot.Meta.PendingOperations) == 0 && h.snapshot.Meta.QueuedPreviews == nil)
	require.That(t, before.QueuedPreviews[op.ID].Text == "waiting" && before.PendingOperations[0].State == "queued")
	_, err = h.cancelRoute(op.ID)
	require.That(t, err != nil && wireErr(err).Reason == "already_dispatched" && h.s.queueMemory.Load() == 0, err)
}

func TestCodexReceiptAfterWriterExit(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"accepted", "in_flight", "lost_ack", "accepted_write_failure", "unknown_write_failure", "acknowledged", "replacement"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			idx, err := catalog.Open("", backend.IndexFormat())
			require.NoError(t, err)
			defer idx.Close()
			f := &executionFake{
				Fake:   drivertest.New(drivertest.Config{Kind: "codex", Models: []driver.Model{{Provider: "p", ID: "m"}}}),
				policy: driver.ExecutionPolicy{LateTurnReceipt: true},
			}
			cwd := t.TempDir()
			key := f.Seed("thread", cwd, "", nil)
			reg, err := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "codex", Driver: f, Health: driver.Ready})
			require.NoError(t, err)
			l, _, err := idx.Observe(ctx, "cx", driver.Metadata{Key: key, CWD: cwd})
			require.NoError(t, err)
			s := &Server{ctx: ctx, backends: reg, index: idx, ledger: idx}
			h := &handle{s: s, jobs: make(chan func()), logicalID: l.ID, nativeRef: catalog.NativeRef{Instance: "cx", Key: key, Availability: "available"}}
			defer func() { cancel(); h.ops.Wait() }()
			h.routes.presentation.read = evidenceLoading // keep unrelated presentation reads off the mailbox
			w, err := h.routes.controller.Open(ctx, reg, "cx", driver.OpenRequest{Epoch: 1, CWD: cwd, Resume: &key})
			require.NoError(t, err)
			defer w.Close()
			h.routes.writer, h.routes.epoch = w, 1
			entered := make(chan struct{}, 1)
			op, _, err := idx.RegisterOperation(ctx, catalog.Operation{ID: "sent", LogicalID: l.ID, Route: "route", Intent: "next"}, []byte("once"))
			require.NoError(t, err)
			j := &routeInput{op: op, member: h.nativeRef, route: proto.ModelRoute{Provider: "p", Model: "m"}, v: proto.SubmitParams{Text: "once", Intent: "next"}}
			h.routes.sending = j
			gate := drivertest.Gate{Entered: entered, Release: make(chan struct{})}
			switch mode {
			case "in_flight":
				f.Plan(op.ID, drivertest.Script{AfterWrite: gate})
			case "lost_ack":
				f.Plan(op.ID, drivertest.Script{AfterAccept: gate})
			}
			h.writeBound(j, w)
			read := func() catalog.Operation {
				t.Helper()
				row, err := idx.Operation(ctx, op.ID)
				require.NoError(t, err)
				return row
			}
			var receipt func()
			if mode == "in_flight" || mode == "lost_ack" {
				select {
				case <-entered: // Neither the write nor native acceptance is a received ACK.
				case <-time.After(3 * time.Second):
					t.Fatal("no native send")
				}
			} else {
				receipt = nextCodexPost(t, h) // SendAdmitted returned; delay only the actor callback.
			}
			wantAccepted := 1
			if mode == "in_flight" {
				wantAccepted = 0
			}
			require.That(t, f.Counts().AcceptedTurns == wantAccepted && read().State == "send_attempting", f.Counts())
			if mode == "unknown_write_failure" {
				InstallReviewFault(s, op.ID, "unknown")
			}
			err = h.interruptRouteOperations()
			if mode == "unknown_write_failure" {
				require.That(t, err != nil, err)
			} else {
				row := read()
				require.That(t, err == nil && row.State == "unknown" && row.Reason == "writer_closed", row.State, row.Reason, err)
				require.That(t, h.routes.sending == nil && row.Receipt == "", row)
			}
			// BindingExited and the closing event channel can both interrupt.
			require.NoError(t, h.interruptRouteOperations())
			d := h.routes.acceptedDebt
			require.That(t, d != nil && d.mode == awaitLateReceipt && d.retry == nil, "retried before the late receipt")
			d.detach()
			h.retryAccepted()
			require.That(t, h.routes.acceptedDebt == d && d.mode == awaitLateReceipt && d.retry == nil, "detachment retried an empty receipt")
			require.NoError(t, w.Close())
			h.routes.writer = nil
			h.reconcileIdleTail() // release ran first, with no turn ID yet
			if receipt == nil {
				receipt = nextCodexPost(t, h)
			}
			if mode == "accepted_write_failure" {
				InstallReviewFault(s, op.ID, "accepted")
			}
			if mode == "acknowledged" {
				_, err = idx.AcknowledgeOperation(ctx, op.ID)
				require.NoError(t, err)
			}
			require.NoError(t, f.SetTurnEvidence(key, "turn-1", driver.TurnCompleted))
			if mode == "replacement" {
				next, err := h.routes.controller.Open(ctx, reg, "cx", driver.OpenRequest{Epoch: 2, CWD: cwd, Resume: &key})
				require.NoError(t, err)
				defer next.Close()
				other := &routeInput{op: catalog.Operation{ID: "other"}}
				h.routes.writer, h.routes.epoch, h.routes.sending = next, 2, other
				wrong := driver.Receipt{State: driver.Accepted, Disposition: driver.Started, TurnID: "wrong"}
				h.finishBound(j, next, wrong, nil)
				h.finishBound(&routeInput{op: other.op}, w, wrong, nil)
				require.That(t, read().State == "unknown", read())
				receipt()
				row := read()
				require.That(t, row.Receipt == "turn-1" && row.Reason == "terminal_unknown", row)
				require.That(t, h.routes.sending == other && h.routes.writer == next && len(h.routes.turns) == 0, "replacement advanced")
				require.That(t, !h.routes.hasDebt() && !h.reconciling && f.Counts().NativeSends == 1, f.Counts())
				return
			}
			receipt()
			if mode == "accepted_write_failure" {
				require.That(t, read().State == "unknown" && h.routes.acceptedDebt.retryChan() != nil && d.mode == lostReceipt, read())
				h.retryAccepted()
				require.That(t, h.routes.acceptedDebt.retryChan() == nil, "receipt retry outlived its debt")
			}
			require.That(t, !h.routes.hasDebt() && !h.routes.inFlight() && f.Counts().NativeSends == 1, f.Counts())
			if h.reconciling && (mode == "in_flight" || mode == "lost_ack" || mode == "acknowledged") {
				nextCodexPost(t, h)()
			}
			row := read()
			switch mode {
			case "in_flight", "lost_ack":
				require.That(t, row.State == "unknown" && row.Receipt == "" && errors.Is(idx.CheckTail(ctx, l.ID), catalog.ErrUnresolved), row)
			case "acknowledged":
				require.That(t, row.State == "acknowledged" && row.Receipt == "", row)
			default:
				require.That(t, row.State == "accepted" && row.Reason == "terminal_unknown" && row.Receipt == "turn-1", row)
				require.That(t, errors.Is(idx.CheckTail(ctx, l.ID), catalog.ErrUnresolved), "unfenced before idle proof")
				nextCodexPost(t, h)()
				row = read()
				require.That(t, row.State == "completed" && row.Receipt == "turn-1" && f.Counts().NativeSends == 1, row, f.Counts())
			}
		})
	}
}

func interruptReceiptRead(t *testing.T, h *handle) func() {
	t.Helper()
	index := h.s.index
	// Keep the real write ledger but make receipt reads unavailable.
	unavailable, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	require.NoError(t, unavailable.Close())
	h.s.index = unavailable
	return func() { h.s.index = index }
}

func TestPiPreflightQueueCommitLost(t *testing.T) {
	t.Parallel()
	for _, delayed := range []bool{false, true} {
		t.Run(map[bool]string{false: "immediate", true: "delayed"}[delayed], func(t *testing.T) {
			h, active := codexDisplayAttempt(t, "other")
			op, _, err := h.s.index.RegisterOperation(t.Context(), catalog.Operation{
				ID: "preflight", LogicalID: active.LogicalID, Route: active.Route, Intent: "next",
			}, []byte("preflight"))
			require.NoError(t, err)
			// The ledger committed the preflight requeue. Return a write error
			// to the actor so it has to establish whether that write succeeded.
			_, err = h.s.index.AdvanceOperation(t.Context(), op.ID, "registered", "queued", "", "")
			require.NoError(t, err)
			InstallReviewFault(h.s, op.ID, "queued")
			j := &routeInput{op: op, member: h.nativeRef, bytes: 91, v: proto.SubmitParams{Text: "preserved"}}
			h.routes.sending = j
			var restore func()
			if delayed {
				restore = interruptReceiptRead(t, h)
			}
			h.requeueBeforeDispatch(j, "writer_busy")
			if delayed {
				require.That(t, h.routes.hasDebt() && h.routes.paused)
				require.That(t, h.s.queueMemory.Load() == j.bytes, "released the reservation before readback")
				restore()
				h.retryTerminal()
			}
			require.That(t, h.routes.paused && !h.routes.hasDebt() && h.routes.queue.len() == 1 && h.routes.queue.head() == j, "lost the committed queue head")
			require.That(t, j.op.State == "queued" && h.s.queueMemory.Load() == j.bytes && h.routes.queue.bytes == j.bytes)
			require.That(t, h.snapshot.Meta.QueuedPreviews[op.ID].Text == "preserved")
			_, err = h.cancelRoute(op.ID)
			require.NoError(t, err)
			require.That(t, h.s.queueMemory.Load() == 0 && h.routes.queue.bytes == 0)
		})
	}
}

func TestTerminalDebtPartialRetry(t *testing.T) {
	t.Parallel()
	h, first := codexDisplayAttempt(t, "first")
	h.routes.sending = nil
	second, _, err := h.s.index.RegisterOperation(t.Context(), catalog.Operation{
		ID: "second", LogicalID: first.LogicalID, Route: first.Route, Intent: "next",
	}, []byte("second"))
	require.NoError(t, err)
	InstallReviewFault(h.s, first.ID, "failed")
	InstallReviewFault(h.s, second.ID, "failed")
	require.That(t, h.writeTerminal(&routeInput{op: first}, "failed", "", "not_accepted") != nil)
	retry := h.routes.terminalDebt.retryChan()
	require.That(t, h.writeTerminal(&routeInput{op: second}, "failed", "", "not_accepted") != nil)
	require.That(t, retry != nil && h.routes.terminalDebt.retryChan() == retry, "second failure postponed the first retry")

	InstallReviewFault(h.s, second.ID, "failed")
	h.retryTerminal()
	row, err := h.s.index.Operation(t.Context(), first.ID)
	require.NoError(t, err)
	next := h.routes.terminalDebt.retryChan()
	require.That(t, row.State == "failed" && h.routes.hasDebt() && next != nil && next != retry, row)
	h.retryTerminal()
	row, err = h.s.index.Operation(t.Context(), second.ID)
	require.NoError(t, err)
	require.That(t, row.State == "failed" && !h.routes.hasDebt() && h.routes.terminalDebt.retryChan() == nil, row)
}

// A delayed requeue read shares the terminal retry timer, not the CAS
// or its lifetime. Only its resolution or shutdown releases its budget.
func TestMixedTerminalDebt(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"shutdown", "rollback"} {
		t.Run(end, func(t *testing.T) {
			h, prior := codexDisplayAttempt(t, "prior")
			r := &h.routes
			op, _, err := h.s.index.RegisterOperation(t.Context(), catalog.Operation{
				ID: "head", LogicalID: prior.LogicalID, Route: prior.Route, Intent: "next",
			}, []byte("head"))
			require.NoError(t, err)
			j := &routeInput{op: op, member: h.nativeRef, bytes: 91}
			r.sending = j
			InstallReviewFault(h.s, op.ID, "queued")
			InstallReviewFault(h.s, prior.ID, "failed")
			restore := interruptReceiptRead(t, h)
			h.requeueBeforeDispatch(j, "writer_busy")
			require.That(t, h.writeTerminal(&routeInput{op: prior}, "failed", "", "not_accepted") != nil)
			batch := r.terminalDebt
			require.That(t, batch != nil && len(batch.writes) == 2 && batch.writes[op.ID].kind == readRequeue && batch.writes[prior.ID].kind == persistTerminal)
			h.retryTerminal()
			restore()
			row, err := h.s.index.Operation(t.Context(), prior.ID)
			require.NoError(t, err)
			require.That(t, row.State == "failed" && r.terminalDebt != nil && len(r.terminalDebt.writes) == 1 && r.terminalDebt.writes[op.ID].kind == readRequeue, row)
			require.That(t, r.sending == j && !r.preparing(j) && r.paused && r.queue.bytes == j.bytes && h.s.queueMemory.Load() == j.bytes)
			if end == "rollback" {
				// The queue CAS never committed. A subsequent failed terminal
				// CAS must retry only the receipt, without another release.
				InstallReviewFault(h.s, op.ID, "failed")
				h.retryTerminal()
				require.That(t, !r.awaitingReceipt() && r.terminalDebt != nil && r.terminalDebt.writes[op.ID].kind == persistTerminal)
				require.That(t, r.queue.bytes == 0 && h.s.queueMemory.Load() == 0)
				h.retryTerminal()
				row, err = h.s.index.Operation(t.Context(), op.ID)
				require.NoError(t, err)
				require.That(t, row.State == "failed" && !r.hasWork() && !r.hasDebt(), row)
			}
			h.endRoutes()
			require.That(t, h.s.queueMemory.Load() == 0, "lost or double-released queue reservation")
		})
	}
}

func TestPermitCommitReadbackUnavailable(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"registered", "queued"} {
		t.Run(state, func(t *testing.T) {
			h, op := codexDisplayAttempt(t, "permit")
			restore := interruptReceiptRead(t, h)
			writes := &reviewFaultLedger{routeLedger: h.s.ledger, id: op.ID, state: "failed"}
			h.s.ledger = writes
			op.State = state
			j := &routeInput{op: op, bytes: 100}
			h.routes.sending = j
			h.dispatchWriteFailed(j, errors.New("fixture lost commit result"))
			require.That(t, h.routes.hasDebt() && h.routes.paused && h.routes.terminalDebt.retryChan() != nil)
			require.That(t, !h.routes.preparing(j) && h.routes.terminalDebt.writes[op.ID].kind == readPermit)
			h.retryTerminal()
			require.That(t, h.routes.hasDebt() && h.routes.terminalDebt.retryChan() != nil)
			require.That(t, !writes.failed.Load(), "retried a stale write while the permit was unreadable")
			h.s.ledger = writes.routeLedger
			restore()
			h.retryTerminal()
			row, err := h.s.index.Operation(t.Context(), op.ID)
			require.NoError(t, err)
			require.That(t, row.State == "failed" && row.Reason == "dispatch_fenced", row)
			require.That(t, !h.routes.hasDebt() && !h.routes.hasWork() && h.routes.paused && h.routes.terminalDebt.retryChan() == nil, "stale CAS still blocking")
			require.That(t, len(h.routes.pending) == 0 && h.s.queueMemory.Load() == 0)
			backend, _ := h.s.backends.Lookup("cx")
			require.That(t, backend.Driver.(*drivertest.Fake).Counts().NativeSends == 0, "readback authorized a send")
		})
	}
}
