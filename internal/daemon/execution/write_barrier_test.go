package execution_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/execution"
)

type noWriteBarrier struct{ driver.Binding }

func TestMultiBackendStopWithoutBarrier(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	entered, release := make(chan struct{}), make(chan struct{})
	f.Plan("send", drivertest.Script{BeforeWrite: drivertest.Gate{Entered: entered, Release: release}})
	var c execution.Controller
	s := open(t, &c, registry(t, wrap{f, func(b driver.Binding) driver.Binding { return noWriteBarrier{b} }}), 1)
	sent := make(chan error, 1)
	go func() { _, err := s.Send(t.Context(), driver.Input{OperationID: "send", Text: "once"}); sent <- err }()
	<-entered
	if err := s.Stop(t.Context()); !errors.Is(err, driver.ErrBusy) || f.Counts().Stops != 0 {
		t.Fatalf("unguarded stop: %v", err)
	}
	close(release)
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(t.Context()); err != nil || f.Counts().Stops != 1 {
		t.Fatal(err)
	}
}

func TestMultiBackendStopOrdersNativeWrites(t *testing.T) {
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
		if err := <-stopped; !errors.Is(err, context.Canceled) {
			t.Fatalf("stop crossed pre-write gate: %v", err)
		}
		go func() { stopped <- s.Stop(t.Context()) }()
		synctest.Wait()
		if n := f.Counts(); n.NativeSends != 0 || n.Stops != 0 {
			t.Fatal(n)
		}
		close(write)
		if err := <-stopped; err != nil {
			t.Fatal(err)
		}
		if n := f.Counts(); n.NativeSends != 1 || n.Stops != 1 {
			t.Fatal(n)
		}
		select {
		case <-sent:
			t.Fatal("premature acknowledgement")
		default:
		}
		close(ack)
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
	})
}
