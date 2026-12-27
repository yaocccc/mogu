package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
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
				h.routes.sending = nil
				h.routes.requests = []*routeInput{j}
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
				require.That(t, got.State == "failed" && statusOf(got).NotDelivered && got.Reason == "denied", got)
				require.That(t, (<-sub.Done).State == driver.Rejected)
			} else {
				require.That(t, !idx.SettingsVerified(ctx, h.logicalID, key), "stale settings still authorized")
				require.That(t, got.State == "failed" && got.Reason == "settings_unconfirmed", got)
			}
		})
	}
}

func TestTerminalDebtIsNotALiveTurn(t *testing.T) {
	h, op := codexDisplayAttempt(t, "write-failure")
	w := h.routes.writer
	InstallAcceptedWriteFailure(h.s)
	h.routes.history.reading = true // hold the unrelated history refresh
	j := &routeInput{op: op, member: h.nativeRef, dispatch: dispatchAwaitRequest}
	h.routes.sending = nil
	h.routes.requests = []*routeInput{j}
	h.finishRequest(j, w, driver.RequestOutcome{State: driver.Accepted, Outcome: driver.TurnCompleted})
	r := &h.routes
	require.That(t, r.terminalDebt != nil && r.terminalDebt.writes[op.ID].kind == persistOutcome && !r.inFlight() && !r.acceptedFor(w, ""), "terminal debt authorized a live turn")
	require.That(t, errors.Is(h.interruptRouteOperations(), catalog.ErrUnresolved), "lost terminal debt")
	h.retryTerminal()
	row, err := h.s.index.Operation(t.Context(), op.ID)
	require.NoError(t, err)
	require.That(t, row.State == "completed" && row.Receipt == "" && !h.routes.hasDebt(), row)
}

func TestAcceptedUnkeyedDispatchDoesNotInventEnd(t *testing.T) {
	h, op := codexDisplayAttempt(t, "unkeyed")
	h.routes.sending = nil
	op, err := h.s.index.AdvanceOperation(t.Context(), op.ID, op.State, "accepted", "", "")
	require.NoError(t, err)
	n := &turnNotice{op: op.ID}
	h.routes.notice = n
	InstallReviewFault(h.s, op.ID, "completed")
	h.settleDispatch(&routeInput{op: op}, "", driver.TurnCompleted)
	require.That(t, !n.ended && h.routes.notice == nil && h.routes.terminalDebt.pending(op.ID, persistTerminal))
	h.retryTerminal()
	row, err := h.s.index.Operation(t.Context(), op.ID)
	require.That(t, err == nil && row.State == "completed" && row.Receipt == "" && !h.routes.hasDebt(), row, err)
}

func TestTerminalReadbackRequiresMatchingTurn(t *testing.T) {
	h, op := codexDisplayAttempt(t, "readback")
	saved, err := h.s.index.AdvanceOperation(t.Context(), op.ID, op.State, "accepted", "original", "")
	require.NoError(t, err)
	j := &routeInput{op: op}
	for _, turn := range []string{"other", ""} {
		require.That(t, h.tryTerminal(j, "accepted", turn, "") != nil && j.op == op, j.op)
	}
	require.NoError(t, h.tryTerminal(j, "accepted", "original", ""))
	require.That(t, j.op == saved, j.op)
}

func TestDispatchPermitCommittedBeforeWriteError(t *testing.T) {
	h, op := codexDisplayAttempt(t, "permit")
	// SQLite has committed send_attempting, but the caller saw a write error.
	op.State = "registered"
	j := &routeInput{op: op}
	h.routes.sending = j
	h.dispatchWriteFailed(j, errors.New("fixture commit error"))
	row, err := h.s.index.Operation(t.Context(), op.ID)
	require.NoError(t, err)
	require.That(t, row.State == "failed" && row.Reason == "dispatch_fenced", row)
	require.That(t, !h.routes.inFlight() && !h.routes.hasDebt(), "permit was reused or left pending")
}

func TestPreflightFailureRollback(t *testing.T) {
	h, active := codexDisplayAttempt(t, "active")
	op, _, err := h.s.index.RegisterOperation(t.Context(), catalog.Operation{
		ID: "unsent", LogicalID: active.LogicalID, Route: active.Route, Intent: "next",
	}, []byte("unsent"))
	require.NoError(t, err)
	j := &routeInput{op: op, member: h.nativeRef}
	h.routes.sending = j
	h.notifyOperation(op)
	h.publish()
	before := h.snapshot.Meta
	InstallReviewFault(h.s, op.ID, "failed")
	h.routeNotWritten(j, "writer_busy")
	row, err := h.s.index.Operation(t.Context(), op.ID)
	require.That(t, err == nil && row == op && h.routes.hasDebt() && !h.routes.inFlight(), row, err)
	// A concurrent commit must be read back, not overwritten by the retry.
	saved, err := h.s.index.AdvanceOperation(t.Context(), op.ID, "registered", "failed", "", "writer_closed")
	require.NoError(t, err)
	h.retryTerminal()
	row, err = h.s.index.Operation(t.Context(), op.ID)
	require.That(t, err == nil && row == saved && !h.routes.hasDebt(), row, err)
	require.That(t, len(h.snapshot.Meta.PendingOperations) == 0)
	require.That(t, len(before.PendingOperations) == 1 && before.PendingOperations[0] == statusOf(op))
}

func TestPiExitWriterClosedCommitLost(t *testing.T) {
	d := &retryCatalogDriver{Fake: drivertest.New(drivertest.Config{Kind: "pi", Models: []driver.Model{{Provider: "p", ID: "m"}}})}
	h := newCatalogActor(t, d).h
	r := &h.routes
	op, _, err := h.s.index.RegisterOperation(t.Context(), catalog.Operation{
		ID: "sent", LogicalID: h.logicalID, Route: "route", Intent: "next",
	}, []byte("once"))
	require.NoError(t, err)
	fault := &admissionFault{routeLedger: h.s.ledger, id: op.ID, to: "unknown", commitLost: true}
	h.s.ledger = fault
	j := &routeInput{op: op, member: h.nativeRef, route: proto.ModelRoute{Provider: "p", Model: "m"}, v: proto.SubmitParams{Text: "once"}}
	var reply any
	var replyErr error
	j.reply = func(v any, err error) { reply, replyErr = v, err }
	r.sending = j
	d.Plan(op.ID, drivertest.Script{AfterWrite: drivertest.Gate{Err: driver.ErrClosed}})
	h.writeBound(j, r.writer)
	receipt := nextCodexPost(t, h)
	require.That(t, d.Counts().NativeSends == 1 && j.op.State == "send_attempting", d.Counts(), j.op)
	require.NoError(t, d.first.Close())
	nextCodexPost(t, h)() // EOF commits writer_closed but loses the reply.
	nextCodexPost(t, h)() // Reaped with ErrUnconfirmedExit.
	receipt()

	saved, err := h.s.index.Operation(t.Context(), op.ID)
	require.NoError(t, err)
	require.That(t, saved.State == "unknown" && saved.Reason == "writer_closed" && saved.Receipt == "", saved)
	require.That(t, r.writer == nil && r.sending == nil && !r.cleanupFenced, "sending", r.sending != nil, "cleanupFenced", r.cleanupFenced)
	require.That(t, replyErr == nil && reply == statusOf(saved), reply, replyErr)
	require.That(t, len(r.pending) == 1 && r.pending[0] == statusOf(saved) && !r.hasDebt(), r.pending)
	require.That(t, fault.attempts == 1 && d.Counts().NativeSends == 1, fault.attempts, d.Counts())
}

func TestCodexReceiptAfterWriterExit(t *testing.T) {
	for _, mode := range []string{"accepted", "in_flight", "lost_ack", "accepted_write_failure", "accepted_readback", "unknown_write_failure", "unknown_committed", "unknown_unreadable", "acknowledged", "acknowledged_early_end", "replacement"} {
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
			j := &routeInput{op: op, member: h.nativeRef, route: proto.ModelRoute{Provider: "p", Model: "m"}, v: proto.SubmitParams{Text: "once"}}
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
			var restore func()
			switch mode {
			case "acknowledged_early_end":
				h.routes.earlyEnd = map[string]driver.TurnOutcome{"turn-1": driver.TurnCompleted}
			case "unknown_write_failure":
				InstallReviewFault(s, op.ID, "unknown")
			case "unknown_committed", "unknown_unreadable":
				s.ledger = &admissionFault{routeLedger: idx, id: op.ID, to: "unknown", commitLost: true}
				if mode == "unknown_unreadable" {
					restore = interruptReceiptRead(t, h)
				}
			}
			err = h.interruptRouteOperations()
			if restore != nil {
				restore()
			}
			if mode == "unknown_write_failure" || mode == "unknown_unreadable" {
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
			acknowledged := mode == "acknowledged" || mode == "acknowledged_early_end"
			if acknowledged {
				ack, err := idx.AcknowledgeOperation(ctx, op.ID)
				require.NoError(t, err)
				h.notifyOperation(ack)
				h.reconcileIdleTail()
				require.That(t, !h.reconciling, "probed before receipt release")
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
			// A history-only peer cannot see operation events after the writer exits.
			h.phase = proto.PhaseFailed
			p := &peer{ctx: ctx, out: make(chan outgoing, 4)}
			s.peers = map[*peer]bool{p: true}
			if mode == "accepted_readback" {
				_, err = idx.AdvanceOperation(ctx, op.ID, "unknown", "accepted", "turn-1", "")
				require.NoError(t, err)
			}
			receipt()
			if mode == "accepted_write_failure" {
				require.That(t, read().State == "unknown" && h.routes.acceptedDebt.retryChan() != nil && d.mode == lostReceipt, read())
				h.retryAccepted()
				require.That(t, h.routes.acceptedDebt.retryChan() == nil, "receipt retry outlived its debt")
			}
			require.That(t, !h.routes.hasDebt() && !h.routes.inFlight() && f.Counts().NativeSends == 1, f.Counts())
			if acknowledged {
				require.That(t, h.reconciling && errors.Is(idx.CheckTail(ctx, l.ID), catalog.ErrUnresolved), "missing idle probe or released without proof")
			}
			if h.reconciling && (mode == "in_flight" || mode == "lost_ack" || acknowledged) {
				nextCodexPost(t, h)()
			}
			row := read()
			switch mode {
			case "in_flight", "lost_ack":
				require.That(t, row.State == "unknown" && row.Receipt == "" && errors.Is(idx.CheckTail(ctx, l.ID), catalog.ErrUnresolved), row)
			case "acknowledged", "acknowledged_early_end":
				require.That(t, row.State == "acknowledged" && row.Receipt == "", row)
				require.NoError(t, idx.CheckTail(ctx, l.ID))
			default:
				require.That(t, row.State == "accepted" && row.Reason == "terminal_unknown" && row.Receipt == "turn-1", row)
				require.That(t, len(h.routes.pending) == 1 && h.routes.pending[0] == statusOf(row), "stale pending receipt", h.routes.pending, row)
				require.That(t, h.lastUserAt == row.EvidenceAfter && h.lastUserAt > 0, "late receipt lost dispatch time")
				require.That(t, len(p.out) == 1, "missing history refresh on late acceptance")
				var msg proto.Frame
				require.NoError(t, json.Unmarshal((<-p.out).data, &msg))
				require.That(t, msg.Event == proto.EventSessionsChanged, msg)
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

func TestPiPreflightFailureCommitLost(t *testing.T) {
	for _, delayed := range []bool{false, true} {
		t.Run(map[bool]string{false: "immediate", true: "delayed"}[delayed], func(t *testing.T) {
			h, active := codexDisplayAttempt(t, "other")
			op, _, err := h.s.index.RegisterOperation(t.Context(), catalog.Operation{
				ID: "preflight", LogicalID: active.LogicalID, Route: active.Route, Intent: "next",
			}, []byte("preflight"))
			require.NoError(t, err)
			// The terminal write committed, but the actor lost the result.
			saved, err := h.s.index.AdvanceOperation(t.Context(), op.ID, "registered", "failed", "", "writer_busy")
			require.NoError(t, err)
			InstallReviewFault(h.s, op.ID, "failed")
			j := &routeInput{op: op, member: h.nativeRef}
			h.routes.sending = j
			h.notifyOperation(op)
			var restore func()
			if delayed {
				restore = interruptReceiptRead(t, h)
			}
			h.routeNotWritten(j, "writer_busy")
			if delayed {
				require.That(t, !h.routes.inFlight() && h.routes.hasDebt() && h.routes.terminalDebt.writes[op.ID].kind == persistTerminal && len(h.routes.pending) == 1)
				restore()
				h.retryTerminal()
			}
			row, err := h.s.index.Operation(t.Context(), op.ID)
			require.That(t, err == nil && row == saved && !h.routes.inFlight() && !h.routes.hasDebt(), row, err)
			require.That(t, len(h.snapshot.Meta.PendingOperations) == 0)
		})
	}
}

type lateReceiptDriver struct{ *streamBenchDriver }

func (*lateReceiptDriver) ExecutionPolicy() driver.ExecutionPolicy {
	return driver.ExecutionPolicy{LateTurnReceipt: true, EOF: driver.ReleaseOnEOF}
}

func TestDelegateEndBeforeExitAndLateACK(t *testing.T) {
	for _, mode := range []string{
		"matching", "accepted", "completed", "both", "accepted_committed", "completed_committed",
		"other-turn", "no-verdict", "acknowledged", "acknowledged_retry", "failed_retry", "already-reported", "steer",
	} {
		t.Run(mode, func(t *testing.T) { testDelegateLateACK(t, mode) })
	}
}

func testDelegateLateACK(t *testing.T, mode string) {
	ctx := t.Context()
	f := &lateReceiptDriver{&streamBenchDriver{Fake: drivertest.New(drivertest.Config{
		Kind: "fake", Models: []driver.Model{{Provider: "p", ID: "m"}},
	})}}
	reg, err := driver.NewRegistry(driver.Instance{ID: "cx", Kind: "fake", Driver: f, Health: driver.Ready})
	require.NoError(t, err)
	s := &Server{ctx: ctx, backends: reg}
	h := newHandle(s, "", t.TempDir())
	w, err := h.routes.controller.Open(ctx, reg, "cx", driver.OpenRequest{Epoch: 1, CWD: h.state.Cwd})
	require.NoError(t, err)
	h.routes.writer, h.routes.epoch = w, 1
	parent := newHandle(s, "", h.state.Cwd)
	parent.logicalID = displayAttempt(t, h, "parent").LogicalID
	s.byLogical = map[string]*handle{parent.logicalID: parent}
	defer func() {
		parent.dropParked()
		close(h.done)
		_ = w.Close()
		h.ops.Wait()
		s.wg.Wait()
	}()
	child, err := s.index.BeginCreate(ctx, catalog.Intent{
		OperationID: "create", Instance: "cx", Kind: "fake", Namespace: "child", CWD: h.state.Cwd, DelegatedBy: parent.logicalID,
	})
	require.NoError(t, err)
	h.logicalID, h.delegatedBy = child.ID, parent.logicalID
	op, _, err := s.index.RegisterOperation(ctx, catalog.Operation{
		ID: "dispatch", LogicalID: child.ID, Intent: "next", Route: "route", Delegated: true,
	}, []byte("once"))
	require.NoError(t, err)
	read := func() catalog.Operation {
		t.Helper()
		row, err := s.index.Operation(ctx, op.ID)
		require.NoError(t, err)
		return row
	}

	h.watchRoute(w)
	nextCodexPost(t, h)() // IdentityReady
	release := make(chan struct{})
	f.Plan(op.ID, drivertest.Script{AfterAccept: drivertest.Gate{Release: release}})
	replies := 0
	j := &routeInput{op: op, member: h.nativeRef, delegatedAt: 1, route: proto.ModelRoute{Provider: "p", Model: "m"},
		v: proto.SubmitParams{Text: "once"}, reply: func(any, error) { replies++ }}
	h.routes.sending = j
	h.writeBound(j, w)
	nextCodexPost(t, h)() // TurnStarted
	close(release)
	ack := nextCodexPost(t, h) // hold the successful send callback
	wantSends := 1
	if mode == "steer" {
		ack() // The primary is accepted. Only the steer's ACK arrives after EOF.
		require.That(t, read().State == "accepted" && replies == 1)
		for h.routes.history.active() {
			nextCodexPost(t, h)() // Primary ACK also reads through the user message.
		}
		op, _, err = s.index.RegisterOperation(ctx, catalog.Operation{
			ID: "steer", LogicalID: child.ID, Intent: "steer", Route: "route", Delegated: true,
		}, []byte("follow-up"))
		require.NoError(t, err)
		j = &routeInput{op: op, member: h.nativeRef, route: j.route,
			v: proto.SubmitParams{Text: "follow-up"}, reply: func(any, error) { replies++ }}
		h.routes.sending = j
		h.writeBound(j, w)
		ack = nextCodexPost(t, h)
		wantSends = 2
		require.That(t, f.Counts().NativeSends == wantSends, f.Counts())
	}
	n := h.routes.notice
	turn, outcome := "turn-1", driver.TurnCompleted
	if mode == "other-turn" {
		turn = "other"
	} else if mode == "no-verdict" {
		outcome = driver.NoTurnEvidence
	}
	require.NoError(t, f.Emit(f.binding, driver.Event{Kind: driver.MessageUpdated, TurnID: turn, Text: "result", Display: &driver.DisplayUpdate{Finished: true}}))
	require.NoError(t, f.Emit(f.binding, driver.Event{Kind: driver.TurnEnded, TurnID: turn, Outcome: outcome}))
	nextCodexPost(t, h)()
	nextCodexPost(t, h)()
	require.That(t, n != nil && n.op == "dispatch" && n.output == "result" && n.ended && h.routes.earlyEnd[turn] == outcome && read().State == "send_attempting")
	if mode == "already-reported" {
		digest := reportDigest("result")
		n.lastReport = &digest
	}

	require.NoError(t, w.Close())
	nextCodexPost(t, h)() // EOF before the ACK
	nextCodexPost(t, h)() // release
	// Duplicate exit cannot discard the evidence.
	require.NoError(t, h.interruptRouteOperations())
	require.That(t, h.routes.writer == nil && replies == wantSends && read().State == "unknown" && read().ResultDigest == "", read())
	switch mode {
	case "matching":
		// Neither an unrelated operation nor a stale epoch can take the verdict.
		d := h.routes.acceptedDebt
		h.finishBound(&routeInput{op: catalog.Operation{ID: "other"}}, w, driver.Receipt{State: driver.Accepted, TurnID: turn}, nil)
		d.epoch++
		ack()
		d.epoch--
		require.That(t, read().State == "unknown" && h.routes.acceptedDebt == d, read())
	case "acknowledged":
		_, err = s.index.AcknowledgeOperation(ctx, op.ID)
		require.NoError(t, err)
	case "accepted_committed", "completed_committed":
		s.ledger = &admissionFault{routeLedger: s.ledger, id: op.ID, to: strings.TrimSuffix(mode, "_committed"), commitLost: true}
	case "acknowledged_retry", "failed_retry":
		InstallReviewFault(s, op.ID, "completed")
	case "both":
		InstallReviewFault(s, op.ID, "accepted")
		InstallReviewFault(s, op.ID, "completed")
	case "accepted", "completed":
		InstallReviewFault(s, op.ID, mode)
	}
	ack()
	ack() // duplicate callback cannot claim a pending write or report twice
	checkPending := func(state, receipt string) {
		t.Helper()
		require.That(t, h.routes.terminalDebt.pending(op.ID, persistOutcome) && errors.Is(h.interruptRouteOperations(), catalog.ErrUnresolved))
		row := read()
		d := h.routes.terminalDebt.writes[op.ID]
		require.That(t, row.State == state && row.Receipt == receipt && row.ResultDigest == "" && d.op == row && d.receipt == turn && d.outcome == outcome, row, d)
		require.That(t, h.routes.notice == n && !h.routes.inFlight() && replies == 1 && f.Counts().NativeSends == 1)
	}
	if mode == "accepted" || mode == "both" {
		checkPending("unknown", "")
		h.retryTerminal() // In "both", acceptance commits but the terminal write fails.
		ack()
	}
	if mode == "completed" || mode == "both" || mode == "acknowledged_retry" || mode == "failed_retry" {
		checkPending("accepted", turn)
		switch mode {
		case "acknowledged_retry":
			_, err = s.index.AcknowledgeOperation(ctx, op.ID)
			require.NoError(t, err)
		case "failed_retry":
			_, err = s.index.AdvanceOperation(ctx, op.ID, "accepted", "failed", turn, "interrupted")
			require.NoError(t, err)
		}
		guard := &reviewFaultLedger{routeLedger: s.ledger, id: op.ID, state: "accepted"}
		s.ledger = guard
		h.retryTerminal()
		require.That(t, !guard.failed.Load(), "terminal retry repeated acceptance")
	}
	row := read()
	wantReports := 0
	switch mode {
	case "steer":
		wantReports = 1
		primary, err := s.index.LastDelegation(ctx, child.ID)
		require.NoError(t, err)
		require.That(t, primary.ID == "dispatch" && primary.State == "completed" && primary.Receipt == turn && primary.ResultDigest == string(s.index.Digest([]byte("result"))))
		require.That(t, row.Intent == "steer" && row.State == "completed" && row.Receipt == turn && row.ResultDigest == "", row)
	case "other-turn", "no-verdict":
		require.That(t, row.State == "accepted" && row.Receipt == "turn-1" && row.Reason == "terminal_unknown" && row.ResultDigest == "", row)
	case "acknowledged", "acknowledged_retry":
		require.That(t, row.State == "acknowledged" && row.ResultDigest == "", row)
	case "failed_retry":
		require.That(t, row.State == "failed" && row.Reason == "interrupted" && row.ResultDigest == "", row)
	default:
		if mode != "already-reported" {
			wantReports = 1
		}
		require.That(t, row.State == "completed" && row.Receipt == "turn-1" && row.ResultDigest == string(s.index.Digest([]byte("result"))), row.State, row.Reason, row.Receipt, row.ResultDigest)
	}
	require.That(t, replies == wantSends && f.Counts().NativeSends == wantSends && f.Counts().AcceptedTurns == 1, replies, f.Counts())
	require.That(t, h.routes.writer == nil && !h.routes.inFlight() && !h.routes.hasDebt() && h.routes.notice == nil)

	// Count actual submissions to the parent's mailbox without dispatching them.
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	reports := 0
	for {
		select {
		case <-parent.arrived:
			parent.parkMu.Lock()
			for _, call := range parent.parked {
				call.p.reply(call.id, nil, nil)
				reports++
			}
			parent.parked = nil
			parent.parkMu.Unlock()
		case <-done:
			require.That(t, reports == wantReports, reports, wantReports)
			return
		case <-time.After(3 * time.Second):
			t.Fatal("parent report did not finish")
		}
	}
}

func TestDelegateResultSurvivesWriterExit(t *testing.T) {
	for _, fail := range []string{"accepted", "completed", "keyed", "other-turn", "other-epoch", "unkeyed"} {
		t.Run(fail, func(t *testing.T) {
			ctx := t.Context()
			h, parent := codexDisplayAttempt(t, "parent")
			idx := h.s.index
			child, err := idx.BeginCreate(ctx, catalog.Intent{
				OperationID: "create", Instance: "cx", Kind: "fake", Namespace: "child", CWD: "/fixture", DelegatedBy: parent.LogicalID,
			})
			require.NoError(t, err)
			h.logicalID, h.delegatedBy, h.routes.sending = child.ID, parent.LogicalID, nil
			op, _, err := idx.RegisterOperation(ctx, catalog.Operation{
				ID: "dispatch", LogicalID: child.ID, Intent: "next", Route: "route", Delegated: true,
			}, []byte("once"))
			require.NoError(t, err)
			op, err = idx.AdvanceOperation(ctx, op.ID, "registered", "send_attempting", "", "")
			require.NoError(t, err)
			// An explicit report suppresses a second wake, not the result locator.
			digest := reportDigest("result")
			n := &turnNotice{op: op.ID, delegatedAt: 1, output: "result", outputDigest: digest, lastReport: &digest}
			h.routes.notice = n
			turn := "turn"
			switch fail {
			case "accepted":
				turn = ""
				InstallReviewFault(h.s, op.ID, fail)
				h.settleDispatch(&routeInput{op: op}, turn, driver.TurnCompleted)
			case "completed":
				InstallReviewFault(h.s, op.ID, fail)
				op, err = idx.AdvanceOperation(ctx, op.ID, op.State, "accepted", turn, "")
				require.NoError(t, err)
				n.turn, n.ended = turn, true
				h.settleDispatch(&routeInput{op: op}, turn, driver.TurnCompleted)
			default:
				if fail == "unkeyed" {
					turn = "" // Requires independent idle proof.
				}
				n.turn, n.ended = turn, true
				if fail == "other-turn" {
					n.turn = "other"
				}
				h.routes.earlyEnd = map[string]driver.TurnOutcome{n.turn: driver.TurnCompleted}
				h.routes.sending = &routeInput{op: op, member: h.nativeRef}
				InstallReviewFault(h.s, op.ID, "accepted")
				h.finishRoute(h.routes.sending, driver.Receipt{State: driver.Accepted, Disposition: driver.Started, TurnID: turn}, "")
				if fail != "keyed" {
					if fail == "other-epoch" {
						h.routes.acceptedDebt.epoch++
					}
					require.NoError(t, h.interruptRouteOperations())
					row, err := idx.Operation(ctx, op.ID)
					require.That(t, err == nil && row.State == "accepted" && row.Reason == "terminal_unknown" && row.ResultDigest == "" && h.routes.notice == nil, row, err)
					return
				}
				InstallReviewFault(h.s, op.ID, "accepted") // EOF retry fails too.
			}
			row, err := idx.Operation(ctx, op.ID)
			require.That(t, err == nil && row.State == op.State && row.ResultDigest == "", row, err)
			require.That(t, errors.Is(h.interruptRouteOperations(), catalog.ErrUnresolved), "lost pending receipt")
			row, err = idx.Operation(ctx, op.ID)
			require.That(t, err == nil && row.ResultDigest == "" && h.routes.notice == n, "lost or reported before persistence", row, err)
			h.retryTerminal()
			row, err = idx.Operation(ctx, op.ID)
			require.That(t, err == nil && row.State == "completed" && row.Receipt == turn && row.ResultDigest == string(idx.Digest([]byte("result"))), "lost delegated result on writer exit", row, err)
			require.That(t, h.routes.notice == nil && !h.routes.hasDebt(), "did not consume pending result")
		})
	}
}

func TestTerminalDebtPartialRetry(t *testing.T) {
	h, first := codexDisplayAttempt(t, "first")
	h.routes.sending = nil
	second, _, err := h.s.index.RegisterOperation(t.Context(), catalog.Operation{
		ID: "second", LogicalID: first.LogicalID, Route: first.Route, Intent: "next",
	}, []byte("second"))
	require.NoError(t, err)
	// A prior retry may have cleared an entry before the remaining writes.
	h.deferReceipt("prior", terminalWrite{kind: readPermit})
	InstallReviewFault(h.s, first.ID, "failed")
	InstallReviewFault(h.s, second.ID, "failed")
	require.That(t, h.writeTerminal(&routeInput{op: first}, "failed", "", "not_accepted") != nil)
	retry := h.routes.terminalDebt.retryChan()
	require.That(t, h.writeTerminal(&routeInput{op: second}, "failed", "", "not_accepted") != nil)
	require.That(t, retry != nil && h.routes.terminalDebt.retryChan() == retry, "second failure postponed the first retry")

	delete(h.routes.terminalDebt.writes, "prior")
	InstallReviewFault(h.s, second.ID, "failed")
	h.retryTerminal()
	row, err := h.s.index.Operation(t.Context(), first.ID)
	require.NoError(t, err)
	next := h.routes.terminalDebt.retryChan()
	require.That(t, row.State == "failed", row)
	require.That(t, h.routes.hasDebt() && next != nil && next != retry, "second write must wait for the next retry")
	h.retryTerminal()
	row, err = h.s.index.Operation(t.Context(), second.ID)
	require.NoError(t, err)
	require.That(t, row.State == "failed" && !h.routes.hasDebt() && h.routes.terminalDebt.retryChan() == nil, row)
}

// A delayed permit read shares the terminal retry timer, not the CAS.
func TestMixedTerminalDebt(t *testing.T) {
	for _, end := range []string{"shutdown", "rollback"} {
		t.Run(end, func(t *testing.T) {
			h, prior := codexDisplayAttempt(t, "prior")
			r := &h.routes
			op, _, err := h.s.index.RegisterOperation(t.Context(), catalog.Operation{
				ID: "head", LogicalID: prior.LogicalID, Route: prior.Route, Intent: "next",
			}, []byte("head"))
			require.NoError(t, err)
			j := &routeInput{op: op, member: h.nativeRef}
			r.sending = j
			InstallReviewFault(h.s, prior.ID, "failed")
			restore := interruptReceiptRead(t, h)
			h.dispatchWriteFailed(j, errors.New("fixture permit rollback"))
			require.That(t, h.writeTerminal(&routeInput{op: prior}, "failed", "", "not_accepted") != nil)
			batch := r.terminalDebt
			require.That(t, batch != nil && len(batch.writes) == 2 && batch.writes[op.ID].kind == readPermit && batch.writes[prior.ID].kind == persistTerminal)
			h.retryTerminal()
			restore()
			row, err := h.s.index.Operation(t.Context(), prior.ID)
			require.NoError(t, err)
			require.That(t, row.State == "failed" && r.terminalDebt != nil && len(r.terminalDebt.writes) == 1 && r.terminalDebt.writes[op.ID].kind == readPermit, row)
			require.That(t, r.sending == j && !r.preparing(j) && r.terminalDebt.retryChan() != nil)
			if end == "rollback" {
				// The permit CAS never committed. A subsequent failed terminal
				// CAS must retry only the receipt, without dispatch.
				InstallReviewFault(h.s, op.ID, "failed")
				h.retryTerminal()
				require.That(t, !r.awaitingReceipt() && r.terminalDebt != nil && r.terminalDebt.writes[op.ID].kind == persistTerminal)
				h.retryTerminal()
				row, err = h.s.index.Operation(t.Context(), op.ID)
				require.NoError(t, err)
				require.That(t, row.State == "failed" && row.Reason == "dispatch_fenced" && !r.inFlight() && !r.hasDebt(), row)
			}
			h.endRoutes()
			row, err = h.s.index.Operation(t.Context(), op.ID)
			require.That(t, err == nil && (end == "shutdown" && row.State == "registered" || end == "rollback" && row.State == "failed"), row, err)
			backend, _ := h.s.backends.Lookup("cx")
			require.That(t, backend.Driver.(*drivertest.Fake).Counts().NativeSends == 0, "shutdown authorized a write")
		})
	}
}

func TestPermitCommitReadbackUnavailable(t *testing.T) {
	h, op := codexDisplayAttempt(t, "permit")
	restore := interruptReceiptRead(t, h)
	writes := &reviewFaultLedger{routeLedger: h.s.ledger, id: op.ID, state: "failed"}
	h.s.ledger = writes
	op.State = "registered"
	j := &routeInput{op: op}
	h.routes.sending = j
	h.dispatchWriteFailed(j, errors.New("fixture lost commit result"))
	require.That(t, h.routes.hasDebt() && h.routes.terminalDebt.retryChan() != nil)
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
	require.That(t, !h.routes.hasDebt() && !h.routes.inFlight() && h.routes.terminalDebt.retryChan() == nil, "stale CAS still blocking")
	require.That(t, len(h.routes.pending) == 0)
	backend, _ := h.s.backends.Lookup("cx")
	require.That(t, backend.Driver.(*drivertest.Fake).Counts().NativeSends == 0, "readback authorized a send")
}
