package execution_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/require"
)

func registry(t *testing.T, d driver.Driver) *driver.Registry {
	t.Helper()
	r, err := driver.NewRegistry(driver.Instance{ID: "mem", Kind: "fake", Health: driver.Ready, Driver: d})
	require.NoError(t, err)
	return r
}
func open(t *testing.T, c *execution.Controller, r *driver.Registry, epoch uint64) *execution.Session {
	t.Helper()
	s, err := c.Open(t.Context(), r, "mem", driver.OpenRequest{CWD: "workspace", Epoch: epoch})
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

type policyDriver struct {
	driver.Driver
	policy driver.ExecutionPolicy
}

func (d *policyDriver) ExecutionPolicy() driver.ExecutionPolicy { return d.policy }

func TestExecutionPolicySnapshot(t *testing.T) {
	var c execution.Controller
	f := drivertest.New(drivertest.Config{})
	plain := open(t, &c, registry(t, f), 1)
	require.That(t, plain.ExecutionPolicy() == (driver.ExecutionPolicy{}) && plain.CanConfirmIdle(), plain.ExecutionPolicy())
	require.NoError(t, plain.Close())

	// Wrapping the binding hides its idle proof. A policy doesn't supply
	// missing operations, and a missing optional next check remains a no-op.
	want := driver.ExecutionPolicy{UnkeyedTurns: true}
	d := &policyDriver{Driver: wrap{f, func(b driver.Binding) driver.Binding { return struct{ driver.Binding }{b} }}, policy: want}
	r := registry(t, d)
	s := open(t, &c, r, 2)
	d.policy = driver.ExecutionPolicy{LateTurnReceipt: true}
	require.That(t, s.ExecutionPolicy() == want && !s.CanConfirmIdle(), s.ExecutionPolicy())
	require.NoError(t, s.CheckNext(t.Context()))
	idle, err := s.ConfirmIdle(t.Context())
	require.That(t, !idle && errors.Is(err, driver.ErrUnavailable), idle, err)
	require.NoError(t, s.Close())
	next := open(t, &c, r, 3)
	require.That(t, next.ExecutionPolicy() == d.policy && s.ExecutionPolicy() == want, next.ExecutionPolicy(), s.ExecutionPolicy())
}

func TestMultiBackendControllerRoundTrip(t *testing.T) {
	f := drivertest.New(drivertest.Config{IDs: []string{"original", "replacement"}})
	r := registry(t, f)
	var c execution.Controller
	s := open(t, &c, r, 1)
	src := s.Source()
	require.That(t, src.Epoch == 1 && src.Key.ID == "original", src)
	_, err := c.Open(t.Context(), r, "mem", driver.OpenRequest{CWD: "workspace", Epoch: 2})
	require.That(t, errors.Is(err, driver.ErrBusy), err)
	receipt, err := s.Send(t.Context(), driver.Input{OperationID: "op", Text: "hello"})
	require.That(t, err == nil && receipt.State == driver.Accepted && receipt.Disposition == driver.Started, receipt, err)
	require.NoError(t, s.Stop(t.Context()))
	for idx, k := range []driver.EventKind{driver.IdentityReady, driver.TurnStarted, driver.TurnEnded} {
		e, ok := <-s.Events()
		require.That(t, ok && e.Kind == k && e.Source == src && e.Seq == uint64(idx+1) && (idx <= 0 || e.TurnID == receipt.TurnID), e)
	}
	require.NoError(t, s.Close())
	_, ok := <-s.Events()
	require.That(t, !ok, "pump alive after close")
	_, err = c.Open(t.Context(), r, "mem", driver.OpenRequest{CWD: "workspace", Epoch: 1})
	require.That(t, errors.Is(err, execution.ErrEpoch), err)
	s2 := open(t, &c, r, 2)
	rec, err := s.Send(t.Context(), driver.Input{OperationID: "late", Text: "late"})
	require.That(t, rec.State == driver.NotWritten && errors.Is(err, driver.ErrClosed), rec, err)
	require.NoError(t, s.Close()) // old handle must not release replacement
	n := f.Counts()
	require.That(t, n.Created == 2 && n.Writers == 1 && n.MaxWriters == 1 && n.NativeSends == 1 && n.AcceptedTurns == 1 && n.Stops == 1, n)
	require.That(t, s2.Source().Key.ID == "replacement", s2.Source())
}

type heldFork struct {
	driver.Binding
	entered, release chan struct{}
}

func (b *heldFork) Fork(ctx context.Context, req driver.ForkRequest) (driver.ForkResult, error) {
	close(b.entered)
	select {
	case <-b.release:
		return driver.ForkResult{Turn: 1}, nil
	case <-ctx.Done():
		return driver.ForkResult{}, ctx.Err()
	}
}

func TestForkDoesNotReserveSend(t *testing.T) {
	b := &heldFork{entered: make(chan struct{}), release: make(chan struct{})}
	f := drivertest.New(drivertest.Config{})
	r := registry(t, wrap{f, func(inner driver.Binding) driver.Binding {
		b.Binding = inner
		return b
	}})
	var c execution.Controller
	s := open(t, &c, r, 1)
	done := make(chan error, 1)
	go func() {
		_, err := s.Fork(t.Context(), driver.ForkRequest{Key: s.Source().Key})
		done <- err
	}()
	select {
	case <-b.entered:
	case err := <-done:
		t.Fatal("fork not admitted", err)
	}
	receipt, err := s.Send(t.Context(), driver.Input{OperationID: "op", Text: "independent"})
	close(b.release)
	require.NoError(t, <-done)
	require.That(t, err == nil && receipt.State == driver.Accepted, receipt, err)
}

func TestForkRequiresNativeCapability(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	var c execution.Controller
	s := open(t, &c, registry(t, f), 1)
	req := driver.ForkRequest{Key: s.Source().Key}
	_, err := s.Fork(t.Context(), req)
	require.That(t, errors.Is(err, driver.ErrUnavailable), err)
	_, err = s.Fork(t.Context(), driver.ForkRequest{})
	require.That(t, errors.Is(err, execution.ErrIdentity), err)
	require.NoError(t, s.Close())
	_, err = s.Fork(t.Context(), req)
	require.That(t, errors.Is(err, driver.ErrClosed) && f.Counts().NativeSends == 0, err)
}

func TestCompactRequiresNativeCapability(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	var c execution.Controller
	s := open(t, &c, registry(t, f), 1)
	err := s.Compact(t.Context(), "")
	require.That(t, errors.Is(err, driver.ErrUnavailable) && f.Counts().NativeSends == 0, err)
	require.NoError(t, s.Close())
	require.That(t, errors.Is(s.Compact(t.Context(), ""), driver.ErrClosed), "stale compact")
}

func TestMultiBackendControllerUnknownDelivery(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	r := registry(t, f)
	var c execution.Controller
	s := open(t, &c, r, 1)
	entered := make(chan struct{})
	f.Plan("op", drivertest.Script{AfterAccept: drivertest.Gate{Entered: entered, Release: make(chan struct{})}})
	type outcome struct {
		r   driver.Receipt
		err error
	}
	out := make(chan outcome, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { r, e := s.Send(ctx, driver.Input{OperationID: "op", Text: "once"}); out <- outcome{r, e} }()
	<-entered
	busy, e := s.Send(t.Context(), driver.Input{OperationID: "another", Text: "busy"})
	require.That(t, busy.State == driver.NotWritten && errors.Is(e, driver.ErrBusy), busy, e)
	cancel()
	o := <-out
	require.That(t, o.r.State == driver.Unknown && errors.Is(o.err, driver.ErrDeliveryUnknown) && errors.Is(o.err, context.Canceled), o)
	n := f.Counts()
	require.That(t, n.NativeSends == 1 && n.AcceptedTurns == 1, n)
}

// Override only the event stream/cleanup result. Creation, sends, identity,
// writer counters and ownership still come from the programmable driver.
type wrap struct {
	driver.Driver
	decorate func(driver.Binding) driver.Binding
}

func (w wrap) Open(ctx context.Context, r driver.OpenRequest) (driver.Binding, error) {
	b, e := w.Driver.Open(ctx, r)
	if e != nil {
		return nil, e
	}
	return w.decorate(b), nil
}

type probeBinding struct {
	driver.Binding
	events   chan driver.Event
	failOnce sync.Once
	failure  error
	source   driver.Source
}

func (b *probeBinding) Events() <-chan driver.Event { return b.events }
func (b *probeBinding) Source() driver.Source       { return b.source }
func (b *probeBinding) Close() error {
	var err error
	b.failOnce.Do(func() { err = b.failure })
	if err != nil {
		return err
	}
	return b.Binding.Close()
}

func TestMultiBackendControllerLateEvents(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	ch := make(chan driver.Event, 128)
	r := registry(t, wrap{f, func(b driver.Binding) driver.Binding {
		return &probeBinding{Binding: b, events: ch, source: b.Source()}
	}})
	var c execution.Controller
	s := open(t, &c, r, 4)
	src := s.Source()
	wrong := src
	wrong.Key.ID = "other"
	old := src
	old.Epoch--
	for _, e := range []driver.Event{{Source: wrong, Seq: 90}, {Source: old, Seq: 91}, {Source: src, Seq: 1}, {Source: src, Seq: 1}, {Source: src, Seq: 2}} {
		ch <- e
	}
	for seq := uint64(1); seq <= 2; seq++ {
		e := <-s.Events()
		require.That(t, e.Source == src && e.Seq == seq, e)
	}
	for i := 3; i <= 100; i++ {
		ch <- driver.Event{Source: src, Seq: uint64(i)}
	}
	// A stalled consumer cannot hold up Close even with more than a full buffer of native events.
	require.NoError(t, s.Close())
	require.That(t, cap(s.Events()) < 98, "unbounded backlog")
}

func TestMultiBackendControllerPartialOpen(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	entered, release := make(chan struct{}), make(chan struct{})
	failure := errors.New("cleanup incomplete")
	r := registry(t, wrap{f, func(b driver.Binding) driver.Binding {
		close(entered)
		<-release
		wrong := b.Source()
		wrong.Epoch++
		return &probeBinding{Binding: b, events: make(chan driver.Event), source: wrong, failure: failure}
	}})
	var c execution.Controller
	req := driver.OpenRequest{CWD: "workspace", Epoch: 1}
	type result struct {
		s   *execution.Session
		err error
	}
	out := make(chan result, 1)
	go func() { s, err := c.Open(t.Context(), r, "mem", req); out <- result{s, err} }()
	<-entered // the driver owns the resource but has not returned it yet
	_, overlap := c.Open(t.Context(), r, "mem", req)
	close(release)
	res := <-out
	require.That(t, errors.Is(overlap, driver.ErrBusy) && errors.Is(res.err, execution.ErrIdentity) && errors.Is(res.err, failure) && res.s != nil, overlap, res.err)
	_, err := c.Open(t.Context(), r, "mem", req)
	require.That(t, errors.Is(err, driver.ErrBusy), err)
	require.NoError(t, res.s.Close())
	n := f.Counts()
	require.That(t, n.Writers == 0 && n.MaxWriters == 1 && n.Created == 1 && n.NativeSends == 0, n)
}

func TestMultiBackendControllerCloseDuringWrite(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	entered := make(chan struct{})
	f.Plan("original", drivertest.Script{AfterWrite: drivertest.Gate{Entered: entered, Release: make(chan struct{})}})
	r := registry(t, f)
	var c execution.Controller
	s := open(t, &c, r, 1)
	result := make(chan error, 1)
	go func() {
		receipt, err := s.Send(t.Context(), driver.Input{OperationID: "original", Text: "pending"})
		if receipt.State != driver.Unknown {
			err = errors.New("not classified unknown")
		}
		result <- err
	}()
	<-entered
	require.NoError(t, s.Stop(t.Context()))
	require.NoError(t, s.Close())
	err := <-result
	require.That(t, errors.Is(err, driver.ErrDeliveryUnknown) && errors.Is(err, driver.ErrClosed), err)
	n := f.Counts()
	require.That(t, n.Writers == 0 && n.NativeSends == 1 && n.AcceptedTurns == 0 && n.Stops == 1, n)
}

// Open already attempted cleanup. Only its caller may decide when to
// retry; a second synchronous timeout inside Controller.Open isn't a join.
type pendingOpenDriver struct {
	driver.Driver
	binding *pendingOpenBinding
	invalid bool
}

type pendingOpenBinding struct {
	driver.Binding
	driver.LiveCatalog
	driver.IdleChecker
	src      driver.Source
	attempts int
}

func (b *pendingOpenBinding) Source() driver.Source { return b.src }
func (b *pendingOpenBinding) Close() error {
	b.attempts++
	if b.attempts == 1 {
		return driver.ErrUnavailable
	}
	return b.Binding.Close()
}

func (d *pendingOpenDriver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	b, err := d.Driver.Open(ctx, req)
	if err != nil {
		return nil, err
	}
	d.binding = &pendingOpenBinding{
		Binding: b, src: b.Source(),
		LiveCatalog: b.(driver.LiveCatalog), IdleChecker: b.(driver.IdleChecker),
	}
	if d.invalid {
		d.binding.src.Epoch++
	}
	return d.binding, errors.Join(driver.ErrSettingsUnconfirmed, d.binding.Close())
}

func TestMultiBackendControllerOwnsPartialCleanup(t *testing.T) {
	for _, invalid := range []bool{false, true} {
		f := drivertest.New(drivertest.Config{})
		d := &pendingOpenDriver{Driver: f, invalid: invalid}
		r := registry(t, d)
		var c execution.Controller
		req := driver.OpenRequest{CWD: "workspace", Epoch: 1}
		s, err := c.Open(t.Context(), r, "mem", req)
		require.That(t, s != nil && errors.Is(err, driver.ErrSettingsUnconfirmed) && errors.Is(err, driver.ErrUnavailable) && d.binding.attempts == 1, "double cleanup", d.binding.attempts, err)
		require.That(t, !s.Active() && (s.Source().Key.ID == "") == invalid && s.Source().Epoch == req.Epoch, "wrong cleanup scope", s.Source())
		require.That(t, !s.CanLiveModels() && !s.CanConfirmIdle(), "failed open still advertised live capabilities")
		_, live := <-s.Events()
		require.That(t, !live, "forwarded a failed writer's events")
		got, err := s.Send(t.Context(), driver.Input{OperationID: "stale", Text: "do not write"})
		require.That(t, errors.Is(err, driver.ErrClosed) && got.State == driver.NotWritten, got, err)
		req.Epoch++
		_, err = c.Open(t.Context(), r, "mem", req)
		require.That(t, err == driver.ErrBusy && f.Counts().NativeSends == 0)
		require.NoError(t, s.Close())
		require.That(t, d.binding.attempts == 2 && f.Counts().Writers == 0)
	}
}

type reapedBinding struct {
	driver.Binding
	closes int
}

func (b *reapedBinding) Close() error {
	b.closes++
	if err := b.Binding.Close(); err != nil {
		return err
	}
	return driver.ErrUnconfirmedExit
}

func TestMultiBackendControllerReapedRelease(t *testing.T) {
	for _, stage := range []string{"live", "failed_open"} {
		t.Run(stage, func(t *testing.T) {
			f := drivertest.New(drivertest.Config{})
			var b *reapedBinding
			r := registry(t, wrap{f, func(raw driver.Binding) driver.Binding {
				b = &reapedBinding{Binding: raw}
				if stage == "failed_open" {
					return &probeBinding{Binding: b, source: raw.Source()} // missing event stream
				}
				return b
			}})
			var c execution.Controller
			s, err := c.Open(t.Context(), r, "mem", driver.OpenRequest{CWD: "workspace", Epoch: 1})
			if stage == "failed_open" {
				require.That(t, s == nil && errors.Is(err, driver.ErrUnconfirmedExit), "retained a reaped binding", err)
			} else {
				require.NoError(t, err)
				require.That(t, s.Close() == driver.ErrUnconfirmedExit, "lost storage verdict")
			}
			next := open(t, &c, registry(t, f), 2)
			if s != nil {
				require.That(t, s.Close() == driver.ErrUnconfirmedExit, "a joining close lost the storage verdict")
			}
			n := f.Counts()
			require.That(t, b.closes == 1 && next.Active() && n.Writers == 1 && n.MaxWriters == 1, b.closes, n)
		})
	}
}

func TestMultiBackendControllerUnconfirmedRelease(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	// A joined cleanup error is not the exact, positive proof of reaping.
	failure := errors.Join(driver.ErrUnconfirmedExit, errors.New("release not confirmed"))
	r := registry(t, wrap{f, func(b driver.Binding) driver.Binding {
		return &probeBinding{Binding: b, events: make(chan driver.Event), source: b.Source(), failure: failure}
	}})
	var c execution.Controller
	s := open(t, &c, r, 1)
	err := s.Close()
	require.That(t, errors.Is(err, failure), err)
	_, err = c.Open(t.Context(), r, "mem", driver.OpenRequest{CWD: "workspace", Epoch: 2})
	require.That(t, errors.Is(err, driver.ErrBusy), err)
	rec, err := s.Send(t.Context(), driver.Input{OperationID: "late", Text: "no"})
	require.That(t, rec.State == driver.NotWritten && errors.Is(err, driver.ErrClosed), rec, err)
	n := f.Counts()
	require.That(t, n.Writers == 1 && n.MaxWriters == 1 && n.NativeSends == 0, n)
	require.NoError(t, s.Close())
	n = f.Counts()
	require.That(t, n.Writers == 0, n)
}

type nextCheckBinding struct {
	driver.Binding
	calls int
	err   error
}

func (b *nextCheckBinding) CheckNext(context.Context) error {
	b.calls++
	return b.err
}

func TestCheckNextLifecycleAndErrors(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	var c execution.Controller
	plain := open(t, &c, registry(t, f), 1)
	require.NoError(t, plain.CheckNext(t.Context()))
	require.NoError(t, plain.Close())
	require.That(t, errors.Is(plain.CheckNext(t.Context()), driver.ErrClosed), "closed binding must not report CheckNext ok")

	checker := &nextCheckBinding{err: driver.ErrBusy}
	s := open(t, &c, registry(t, wrap{f, func(b driver.Binding) driver.Binding {
		checker.Binding = b
		return checker
	}}), 2)
	require.That(t, errors.Is(s.CheckNext(t.Context()), driver.ErrBusy) && checker.calls == 1, checker.calls)
	checker.err = driver.ErrUnavailable
	require.That(t, errors.Is(s.CheckNext(t.Context()), driver.ErrUnavailable) && checker.calls == 2, "binding ErrUnavailable must not be swallowed")
	checker.err = nil
	require.NoError(t, s.CheckNext(t.Context()))
	require.That(t, checker.calls == 3, checker.calls)
	require.NoError(t, s.Close())
	require.That(t, errors.Is(s.CheckNext(t.Context()), driver.ErrClosed) && checker.calls == 3, checker.calls)
}

type compactBinding struct{ driver.Binding }

func (compactBinding) CompactWritten(_ context.Context, _ string, written chan<- struct{}) error {
	if written != nil {
		close(written)
	}
	return nil
}

func TestActionsIntersectsCompact(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	var c execution.Controller
	ceiling := driver.Capabilities{Compact: true, CompactInstructions: true}
	plain := open(t, &c, registry(t, f), 1)
	got := plain.Actions(ceiling)
	require.That(t, !got.Compact && !got.CompactInstructions, got)
	require.NoError(t, plain.Close())

	s := open(t, &c, registry(t, wrap{f, func(b driver.Binding) driver.Binding { return compactBinding{b} }}), 2)
	got = s.Actions(ceiling)
	require.That(t, got.Compact && got.CompactInstructions, got)
	require.NoError(t, s.Close())
	got = s.Actions(ceiling)
	require.That(t, !got.Compact && !got.CompactInstructions, got)
}

type backgroundIdleBinding struct {
	driver.Binding
	fgIdle, bgIdle   bool
	fgErr, bgErr     error
	fgCalls, bgCalls int
}

func (b *backgroundIdleBinding) ConfirmIdle(context.Context) (bool, error) {
	b.fgCalls++
	return b.fgIdle, b.fgErr
}

func (b *backgroundIdleBinding) BackgroundIdle(context.Context) (bool, error) {
	b.bgCalls++
	return b.bgIdle, b.bgErr
}

func TestConfirmReleaseRequiresBackgroundIdle(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	var c execution.Controller
	bg := &backgroundIdleBinding{fgIdle: false, bgIdle: true}
	s := open(t, &c, registry(t, wrap{f, func(b driver.Binding) driver.Binding {
		bg.Binding = b
		return bg
	}}), 1)
	ok, err := s.ConfirmRelease(t.Context())
	require.That(t, !ok && err == nil && bg.fgCalls == 1 && bg.bgCalls == 0, ok, err, bg.fgCalls, bg.bgCalls)
	bg.fgIdle, bg.bgIdle = true, false
	ok, err = s.ConfirmRelease(t.Context())
	require.That(t, !ok && err == nil && bg.fgCalls == 2 && bg.bgCalls == 1, ok, err, bg.fgCalls, bg.bgCalls)
	bg.bgErr = errors.New("background probe failed")
	ok, err = s.ConfirmRelease(t.Context())
	require.That(t, !ok && errors.Is(err, bg.bgErr) && bg.bgCalls == 2, ok, err, bg.bgCalls)
	bg.bgErr, bg.bgIdle = nil, true
	ok, err = s.ConfirmRelease(t.Context())
	require.That(t, ok && err == nil && bg.bgCalls == 3, ok, err, bg.bgCalls)
	require.NoError(t, s.Close())
	ok, err = s.ConfirmRelease(t.Context())
	require.That(t, !ok && errors.Is(err, driver.ErrClosed), ok, err)
}

type targetedExecutionBinding struct {
	driver.Binding
	leaf           string
	state          *driver.StateUpdate
	gotOp, gotTurn string
	stopErr        error
}

func (b *targetedExecutionBinding) InitialLeaf() string               { return b.leaf }
func (b *targetedExecutionBinding) InitialState() *driver.StateUpdate { return b.state }
func (b *targetedExecutionBinding) StopOperation(_ context.Context, op, turn string) error {
	b.gotOp, b.gotTurn = op, turn
	return b.stopErr
}

func TestNamedExecutionCapabilities(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	var c execution.Controller
	plain := open(t, &c, registry(t, f), 1)
	require.That(t, plain.InitialLeaf() == "" && plain.InitialState() == nil, plain.InitialLeaf(), plain.InitialState())
	require.NoError(t, plain.Close())

	thinking := "high"
	st := &driver.StateUpdate{Thinking: &thinking}
	tb := &targetedExecutionBinding{leaf: "leaf-1", state: st, stopErr: driver.ErrBusy}
	s := open(t, &c, registry(t, wrap{f, func(b driver.Binding) driver.Binding {
		tb.Binding = b
		return tb
	}}), 2)
	require.That(t, s.InitialLeaf() == "leaf-1" && s.InitialState() == st, s.InitialLeaf(), s.InitialState())
	err := s.StopChecked(t.Context(), func() (execution.StopTarget, error) {
		return execution.StopTarget{Operation: "op-1", Turn: "turn-1"}, nil
	})
	require.That(t, errors.Is(err, execution.ErrStaleOperation) && tb.gotOp == "op-1" && tb.gotTurn == "turn-1", err, tb.gotOp, tb.gotTurn)
	tb.stopErr = nil
	err = s.StopChecked(t.Context(), func() (execution.StopTarget, error) {
		return execution.StopTarget{Operation: "op-2", Turn: "turn-2"}, nil
	})
	require.That(t, err == nil && tb.gotOp == "op-2" && tb.gotTurn == "turn-2", err, tb.gotOp, tb.gotTurn)
}

type customReceiptBinding struct {
	driver.Binding
	receipt driver.Receipt
}

func (b customReceiptBinding) Send(context.Context, driver.Input) (driver.Receipt, error) {
	return b.receipt, nil
}

type customReceiptIdleBinding struct {
	customReceiptBinding
}

func (customReceiptIdleBinding) ConfirmIdle(context.Context) (bool, error) { return true, nil }

func TestSendRejectsUnrecordableReceipt(t *testing.T) {
	for _, disposition := range []driver.Disposition{driver.Started, driver.Handled} {
		f := drivertest.New(drivertest.Config{})
		var c execution.Controller
		s := open(t, &c, registry(t, wrap{f, func(b driver.Binding) driver.Binding {
			return customReceiptBinding{Binding: b, receipt: driver.Receipt{State: driver.Accepted, Disposition: disposition, TurnID: "opaque id"}}
		}}), 1)
		r, err := s.Send(t.Context(), driver.Input{OperationID: "op", Text: "hi"})
		require.That(t, errors.Is(err, driver.ErrDeliveryUnknown) && r.State == driver.Unknown && r.TurnID == "", r, err)
	}
}

type markedReceiptBinding struct{ customReceiptIdleBinding }

func (markedReceiptBinding) TurnWatermark() uint64 { return 0 }

func TestSpontaneousReceiptContract(t *testing.T) {
	for _, tc := range []struct {
		name        string
		turn        string
		disposition driver.Disposition
		valid       bool
	}{
		{"keyed", "t1", driver.Started, false},
		{"keyed_handled", "t1", driver.Handled, false},
		{"keyed_no_idle", "t1", driver.Started, false},
		{"no_watermark", "", driver.Started, false},
		{"started", "", driver.Started, true},
		{"handled", "", driver.Handled, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := drivertest.New(drivertest.Config{})
			var c execution.Controller
			s := open(t, &c, registry(t, &policyDriver{
				Driver: wrap{f, func(b driver.Binding) driver.Binding {
					r := customReceiptBinding{Binding: b, receipt: driver.Receipt{
						State: driver.Accepted, Disposition: tc.disposition,
						TurnID: tc.turn, AckID: "ack", MessageID: "message",
					}}
					if tc.name == "keyed_no_idle" {
						return r
					}
					idle := customReceiptIdleBinding{r}
					if tc.name == "no_watermark" {
						return idle
					}
					return markedReceiptBinding{idle}
				}},
				policy: driver.ExecutionPolicy{UnkeyedTurns: true, SpontaneousRuns: true},
			}), 1)
			r, err := s.Send(t.Context(), driver.Input{OperationID: "op", Text: "prompt"})
			if tc.valid {
				require.That(t, err == nil && r.State == driver.Accepted && r.Disposition == tc.disposition && r.TurnID == "", r, err)
			} else {
				require.That(t, errors.Is(err, driver.ErrDeliveryUnknown) && r == (driver.Receipt{State: driver.Unknown, AckID: "ack"}), r, err)
			}
			require.NoError(t, s.Close())
		})
	}
}

func TestSendCorrelationContract(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	var c execution.Controller

	// Keyed backend returning Accepted+Started without TurnID must fail closed to Unknown.
	keyedNoTurn := open(t, &c, registry(t, wrap{f, func(b driver.Binding) driver.Binding {
		return customReceiptBinding{Binding: b, receipt: driver.Receipt{State: driver.Accepted, Disposition: driver.Started}}
	}}), 1)
	r, err := keyedNoTurn.Send(t.Context(), driver.Input{OperationID: "op-1", Text: "hi"})
	require.That(t, r.State == driver.Unknown && errors.Is(err, driver.ErrDeliveryUnknown), r, err)
	require.NoError(t, keyedNoTurn.Close())

	// Keyed backend returning Accepted+Handled without TurnID is valid (completes without a turn).
	keyedHandled := open(t, &c, registry(t, wrap{f, func(b driver.Binding) driver.Binding {
		return customReceiptBinding{Binding: b, receipt: driver.Receipt{State: driver.Accepted, Disposition: driver.Handled}}
	}}), 2)
	r, err = keyedHandled.Send(t.Context(), driver.Input{OperationID: "op-2", Text: "/cmd"})
	require.That(t, err == nil && r.State == driver.Accepted && r.Disposition == driver.Handled, r, err)
	require.NoError(t, keyedHandled.Close())

	// UnkeyedTurns without IdleChecker lacks required settlement proof -> Unknown.
	unkeyedNoIdle := open(t, &c, registry(t, &policyDriver{
		Driver: wrap{f, func(b driver.Binding) driver.Binding {
			return customReceiptBinding{Binding: b, receipt: driver.Receipt{State: driver.Accepted, Disposition: driver.Started}}
		}},
		policy: driver.ExecutionPolicy{UnkeyedTurns: true},
	}), 3)
	r, err = unkeyedNoIdle.Send(t.Context(), driver.Input{OperationID: "op-3", Text: "hi"})
	require.That(t, r.State == driver.Unknown && errors.Is(err, driver.ErrDeliveryUnknown), r, err)
	require.NoError(t, unkeyedNoIdle.Close())

	// UnkeyedTurns with IdleChecker may omit TurnID.
	unkeyedWithIdle := open(t, &c, registry(t, &policyDriver{
		Driver: wrap{f, func(b driver.Binding) driver.Binding {
			return customReceiptIdleBinding{customReceiptBinding{Binding: b, receipt: driver.Receipt{State: driver.Accepted, Disposition: driver.Started}}}
		}},
		policy: driver.ExecutionPolicy{UnkeyedTurns: true},
	}), 4)
	r, err = unkeyedWithIdle.Send(t.Context(), driver.Input{OperationID: "op-4", Text: "hi"})
	require.That(t, err == nil && r.State == driver.Accepted && r.Disposition == driver.Started && r.TurnID == "", r, err)
	require.NoError(t, unkeyedWithIdle.Close())
}
