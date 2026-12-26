package execution_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/require"
)

type stubRequestDriver struct {
	mu      sync.Mutex
	binding *stubRequestBinding
	onOpen  func(*stubRequestBinding)
}

func (d *stubRequestDriver) Namespace() string { return "req-ns" }
func (d *stubRequestDriver) ReadHistory(context.Context, driver.NativeKey, driver.Span) (driver.History, error) {
	return driver.History{}, nil
}
func (d *stubRequestDriver) Models(context.Context, string) ([]driver.RouteModel, error) {
	return []driver.RouteModel{{Model: driver.Model{Provider: "local", ID: "m1"}}}, nil
}
func (d *stubRequestDriver) Discover(context.Context, string) (driver.Page, error) {
	return driver.Page{}, nil
}
func (d *stubRequestDriver) Open(_ context.Context, req driver.OpenRequest) (driver.Binding, error) {
	key := driver.NativeKey{Kind: "req", Namespace: "req-ns", ID: "s1"}
	if req.Resume != nil {
		key = *req.Resume
	}
	b := &stubRequestBinding{
		src:       driver.Source{Key: key, Epoch: req.Epoch},
		events:    make(chan driver.Event, 8),
		startedCh: make(chan driver.Input, 4),
		stopCh:    make(chan string, 4),
	}
	if d.onOpen != nil {
		d.onOpen(b)
	}
	d.mu.Lock()
	d.binding = b
	d.mu.Unlock()
	return b, nil
}

type stubRequestBinding struct {
	src       driver.Source
	events    chan driver.Event
	closeOnce sync.Once
	closed    atomic.Bool

	mu         sync.Mutex
	nextResult func(context.Context, driver.Input, chan<- struct{}) (driver.RequestSubmission, error)
	startedCh  chan driver.Input
	stopCh     chan string
}

func (b *stubRequestBinding) Source() driver.Source       { return b.src }
func (b *stubRequestBinding) Events() <-chan driver.Event { return b.events }
func (b *stubRequestBinding) Send(context.Context, driver.Input) (driver.Receipt, error) {
	return driver.Receipt{State: driver.NotWritten}, errors.New("unused")
}
func (b *stubRequestBinding) StartRequest(ctx context.Context, in driver.Input, written chan<- struct{}) (driver.RequestSubmission, error) {
	b.startedCh <- in
	b.mu.Lock()
	fn := b.nextResult
	b.mu.Unlock()
	if fn != nil {
		return fn(ctx, in, written)
	}
	if written != nil {
		close(written)
	}
	done := make(chan driver.RequestOutcome, 1)
	return driver.RequestSubmission{State: driver.RequestPending, Done: done}, nil
}
func (b *stubRequestBinding) Stop(context.Context) error {
	if b.closed.Load() {
		return driver.ErrClosed
	}
	b.stopCh <- ""
	return nil
}
func (b *stubRequestBinding) StopOperation(_ context.Context, op, _ string) error {
	if b.closed.Load() {
		return driver.ErrClosed
	}
	b.stopCh <- op
	return nil
}
func (b *stubRequestBinding) Close() error {
	b.closeOnce.Do(func() {
		b.closed.Store(true)
		close(b.events)
	})
	return nil
}

func TestRequestRunnerHoldsSlotAllowsStopAndSettles(t *testing.T) {
	t.Parallel()
	done := make(chan driver.RequestOutcome, 1)
	d := &stubRequestDriver{
		onOpen: func(b *stubRequestBinding) {
			b.nextResult = func(_ context.Context, _ driver.Input, written chan<- struct{}) (driver.RequestSubmission, error) {
				close(written)
				return driver.RequestSubmission{State: driver.RequestPending, Done: done}, nil
			}
		},
	}
	reg, err := driver.NewRegistry(driver.Instance{ID: "req", Kind: "req", Driver: d, Health: driver.Ready})
	require.NoError(t, err)
	var c execution.Controller
	s, err := c.Open(t.Context(), reg, "req", driver.OpenRequest{CWD: "/tmp", Epoch: 1})
	require.NoError(t, err)
	defer s.Close()
	require.That(t, s.CanStartRequest(), "expected RequestRunner capability")

	ready := make(chan struct{})
	sub, err := s.StartRequestAdmitted(t.Context(), driver.Input{OperationID: "op-1", Text: "hello"}, ready)
	require.NoError(t, err)
	<-ready
	require.That(t, sub.State == driver.RequestPending && sub.Done != nil, sub)

	// Concurrent second send must be rejected as busy while first request is pending.
	sub2, err := s.StartRequestAdmitted(t.Context(), driver.Input{OperationID: "op-2", Text: "two"}, nil)
	require.That(t, errors.Is(err, driver.ErrBusy) && sub2.State == driver.RequestNotWritten, sub2, err)

	// StopChecked must proceed immediately because written was closed.
	err = s.StopChecked(t.Context(), func() (execution.StopTarget, error) {
		return execution.StopTarget{Operation: "op-1"}, nil
	})
	require.NoError(t, err)
	select {
	case op := <-d.binding.stopCh:
		require.That(t, op == "op-1", op)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for StopOperation")
	}

	// Deliver terminal outcome and confirm slot releases cleanly.
	done <- driver.RequestOutcome{State: driver.Accepted, Outcome: driver.TurnInterrupted}
	select {
	case out := <-sub.Done:
		require.That(t, out.State == driver.Accepted && out.Outcome == driver.TurnInterrupted, out)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for RequestOutcome")
	}

	// Subsequent request can now enter the slot.
	done2 := make(chan driver.RequestOutcome, 1)
	d.binding.mu.Lock()
	d.binding.nextResult = func(_ context.Context, _ driver.Input, written chan<- struct{}) (driver.RequestSubmission, error) {
		close(written)
		return driver.RequestSubmission{State: driver.RequestPending, Done: done2}, nil
	}
	d.binding.mu.Unlock()

	sub3, err := s.StartRequestAdmitted(t.Context(), driver.Input{OperationID: "op-3", Text: "three"}, nil)
	require.NoError(t, err)
	require.That(t, sub3.State == driver.RequestPending, sub3)

	// Close while request is pending must resolve wrapped Done with ErrDeliveryUnknown and exit cleanly.
	require.NoError(t, s.Close())
	out3 := <-sub3.Done
	require.That(t, out3.State == driver.Unknown && errors.Is(out3.Err, driver.ErrDeliveryUnknown), out3)
}

func TestRequestRunnerEOF(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"starting", "queued", "queued-closed"} {
		t.Run(mode, func(t *testing.T) {
			d := &stubRequestDriver{}
			reg, err := driver.NewRegistry(driver.Instance{ID: "req", Kind: "req", Driver: d, Health: driver.Ready})
			require.NoError(t, err)
			var c execution.Controller
			s, err := c.Open(t.Context(), reg, "req", driver.OpenRequest{CWD: "/tmp", Epoch: 1})
			require.NoError(t, err)
			defer s.Close()

			start := make(chan struct{})
			done := make(chan driver.RequestOutcome, 1)
			d.binding.nextResult = func(_ context.Context, _ driver.Input, written chan<- struct{}) (driver.RequestSubmission, error) {
				<-start
				close(written)
				return driver.RequestSubmission{State: driver.RequestPending, Done: done}, nil
			}
			submitted := make(chan driver.RequestSubmission, 1)
			go func() {
				sub, _ := s.StartRequestAdmitted(t.Context(), driver.Input{OperationID: "op"}, nil)
				submitted <- sub
			}()
			<-d.binding.startedCh
			if mode == "starting" {
				defer close(start)
				lookedUp := make(chan bool, 1)
				go func() {
					_, ok := s.RequestOutcome("op")
					lookedUp <- ok
				}()
				require.NoError(t, d.binding.Close())
				select {
				case ok := <-lookedUp:
					require.That(t, !ok, "invented verdict while starting")
				case <-time.After(time.Second):
					t.Error("RequestOutcome blocked on StartRequest")
				}
				select {
				case _, ok := <-s.Events():
					require.That(t, !ok)
				case <-time.After(time.Second):
					t.Error("EOF blocked on StartRequest")
				}
				return
			}

			close(start)
			sub := <-submitted
			require.That(t, sub.State == driver.RequestPending)
			want := driver.RequestOutcome{State: driver.Accepted, Outcome: driver.TurnCompleted}
			done <- want
			if mode == "queued-closed" {
				close(done)
			}
			require.NoError(t, d.binding.Close())
			_, open := <-s.Events()
			got, ok := s.RequestOutcome("op")
			require.That(t, !open && ok && got == want, got)
			require.That(t, <-sub.Done == want, "caller and EOF observed different verdicts")
			_, open = <-sub.Done
			require.That(t, !open, "published twice")
		})
	}
}

func TestRequestRunnerImmediateFailuresReleaseSlot(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		state     driver.RequestState
		err       error
		wantState driver.RequestState
		wantUnk   bool
	}{
		{"not-written", driver.RequestNotWritten, errors.New("bad settings"), driver.RequestNotWritten, false},
		{"rejected", driver.RequestRejected, errors.New("denied"), driver.RequestRejected, false},
		{"unknown", driver.RequestUnknown, errors.New("short write"), driver.RequestUnknown, true},
		{"pending-nil-done", driver.RequestPending, nil, driver.RequestUnknown, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &stubRequestDriver{
				onOpen: func(b *stubRequestBinding) {
					b.nextResult = func(_ context.Context, _ driver.Input, written chan<- struct{}) (driver.RequestSubmission, error) {
						close(written)
						return driver.RequestSubmission{State: tc.state}, tc.err
					}
				},
			}
			reg, err := driver.NewRegistry(driver.Instance{ID: "req", Kind: "req", Driver: d, Health: driver.Ready})
			require.NoError(t, err)
			var c execution.Controller
			s, err := c.Open(t.Context(), reg, "req", driver.OpenRequest{CWD: "/tmp", Epoch: 1})
			require.NoError(t, err)
			defer s.Close()

			sub, err := s.StartRequestAdmitted(t.Context(), driver.Input{OperationID: "op-fail", Text: "x"}, nil)
			require.That(t, err != nil && sub.State == tc.wantState, sub, err)
			if tc.wantUnk {
				require.That(t, errors.Is(err, driver.ErrDeliveryUnknown), err)
			}
		})
	}
}
