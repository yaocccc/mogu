package execution_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/require"
)

type noWriteBarrier struct{ driver.Binding }

func TestMultiBackendStopWithoutBarrier(t *testing.T) {
	t.Parallel()
	f := drivertest.New(drivertest.Config{})
	entered, release := make(chan struct{}), make(chan struct{})
	f.Plan("send", drivertest.Script{BeforeWrite: drivertest.Gate{Entered: entered, Release: release}})
	var c execution.Controller
	s := open(t, &c, registry(t, wrap{f, func(b driver.Binding) driver.Binding { return noWriteBarrier{b} }}), 1)
	sent := make(chan error, 1)
	go func() { _, err := s.Send(t.Context(), driver.Input{OperationID: "send", Text: "once"}); sent <- err }()
	<-entered
	err := s.Stop(t.Context())
	require.Thatf(t, errors.Is(err, driver.ErrBusy) && f.Counts().Stops == 0, "unguarded stop: %v", err)
	close(release)
	require.NoError(t, <-sent)
	err = s.Stop(t.Context())
	require.That(t, err == nil && f.Counts().Stops == 1, err)
}

func TestMultiBackendStopOrdersNativeWrites(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := drivertest.New(drivertest.Config{})
		entered, write, ack := make(chan struct{}), make(chan struct{}), make(chan struct{})
		f.Plan("send", drivertest.Script{BeforeWrite: drivertest.Gate{Entered: entered, Release: write}, AfterAccept: drivertest.Gate{Release: ack}})
		var c execution.Controller
		s := open(t, &c, registry(t, f), 1)
		sent, stopped := make(chan error, 1), make(chan error, 1)
		go func() { _, err := s.Send(t.Context(), driver.Input{OperationID: "send", Text: "once"}); sent <- err }()
		<-entered
		ctx, cancel := context.WithCancel(t.Context())
		go func() { stopped <- s.Stop(ctx) }()
		synctest.Wait()
		cancel()
		err := <-stopped
		require.Thatf(t, errors.Is(err, context.Canceled), "stop crossed pre-write gate: %v", err)
		go func() { stopped <- s.Stop(t.Context()) }()
		synctest.Wait()
		n := f.Counts()
		require.That(t, n.NativeSends == 0 && n.Stops == 0, n)
		close(write)
		require.NoError(t, <-stopped)
		n = f.Counts()
		require.That(t, n.NativeSends == 1 && n.Stops == 1, n)
		select {
		case <-sent:
			t.Fatal("premature acknowledgement")
		default:
		}
		close(ack)
		require.NoError(t, <-sent)
	})
}

type silentBarrier struct {
	driver.Binding
	entered chan struct{}
	release chan struct{}
}

func (b *silentBarrier) SendWritten(ctx context.Context, _ driver.Input, _ chan<- struct{}) (driver.Receipt, error) {
	close(b.entered)
	<-b.release
	// Intentionally return without closing written to verify defensive cleanup.
	return driver.Receipt{State: driver.NotWritten}, errors.New("aborted before write")
}

func TestWriteBarrierUnclosedDoesNotDeadlockStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := drivertest.New(drivertest.Config{})
		entered, release := make(chan struct{}), make(chan struct{})
		var c execution.Controller
		s := open(t, &c, registry(t, wrap{f, func(b driver.Binding) driver.Binding {
			return &silentBarrier{Binding: b, entered: entered, release: release}
		}}), 1)
		sent, stopped := make(chan error, 1), make(chan error, 1)
		go func() {
			_, err := s.Send(t.Context(), driver.Input{OperationID: "send", Text: "once"})
			sent <- err
		}()
		<-entered
		go func() { stopped <- s.Stop(t.Context()) }()
		synctest.Wait()
		close(release)
		require.That(t, <-sent != nil)
		require.NoError(t, <-stopped)
	})
}
