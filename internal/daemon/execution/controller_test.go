package execution_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/execution"
)

func registry(t *testing.T, d driver.Driver) *driver.Registry {
	t.Helper()
	r, err := driver.NewRegistry(driver.Instance{ID: "mem", Kind: "fake", Health: driver.Ready, Driver: d})
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func open(t *testing.T, c *execution.Controller, r *driver.Registry, epoch uint64) *execution.Session {
	t.Helper()
	s, err := c.Open(t.Context(), r, "mem", driver.OpenRequest{CWD: "workspace", Epoch: epoch})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}
func TestMultiBackendControllerRoundTrip(t *testing.T) {
	f := drivertest.New(drivertest.Config{IDs: []string{"original", "replacement"}})
	r := registry(t, f)
	var c execution.Controller
	s := open(t, &c, r, 1)
	src := s.Source()
	if src.Epoch != 1 || src.Key.ID != "original" {
		t.Fatal(src)
	}
	if _, err := c.Open(t.Context(), r, "mem", driver.OpenRequest{CWD: "workspace", Epoch: 2}); !errors.Is(err, driver.ErrBusy) {
		t.Fatal(err)
	}
	receipt, err := s.Send(t.Context(), driver.Input{OperationID: "op", Text: "hello"})
	if err != nil || receipt.State != driver.Accepted {
		t.Fatal(receipt, err)
	}
	if err := s.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	for idx, k := range []driver.EventKind{driver.IdentityReady, driver.TurnStarted, driver.TurnEnded} {
		e, ok := <-s.Events()
		if !ok || e.Kind != k || e.Source != src || e.Seq != uint64(idx+1) || idx > 0 && e.TurnID != receipt.TurnID {
			t.Fatal(e)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok := <-s.Events(); ok {
		t.Fatal("pump alive after close")
	}
	if _, err := c.Open(t.Context(), r, "mem", driver.OpenRequest{CWD: "workspace", Epoch: 1}); !errors.Is(err, execution.ErrEpoch) {
		t.Fatal(err)
	}
	s2 := open(t, &c, r, 2)
	if rec, err := s.Send(t.Context(), driver.Input{OperationID: "late", Text: "late"}); rec.State != driver.NotWritten || !errors.Is(err, driver.ErrClosed) {
		t.Fatal(rec, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	} // old handle must not release replacement
	if n := f.Counts(); n.Created != 2 || n.Writers != 1 || n.MaxWriters != 1 || n.NativeSends != 1 || n.AcceptedTurns != 1 || n.Stops != 1 {
		t.Fatal(n)
	}
	if s2.Source().Key.ID != "replacement" {
		t.Fatal(s2.Source())
	}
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
	if r, e := s.Send(t.Context(), driver.Input{OperationID: "another", Text: "busy"}); r.State != driver.NotWritten || !errors.Is(e, driver.ErrBusy) {
		t.Fatal(r, e)
	}
	cancel()
	o := <-out
	if o.r.State != driver.Unknown || !errors.Is(o.err, driver.ErrDeliveryUnknown) || !errors.Is(o.err, context.Canceled) {
		t.Fatal(o)
	}
	if n := f.Counts(); n.NativeSends != 1 || n.AcceptedTurns != 1 {
		t.Fatal(n)
	}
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
		if e := <-s.Events(); e.Source != src || e.Seq != seq {
			t.Fatal(e)
		}
	}
	for i := 3; i <= 100; i++ {
		ch <- driver.Event{Source: src, Seq: uint64(i)}
	}
	// A stalled consumer cannot hold up Close even with more than a full buffer of native events.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if cap(s.Events()) >= 98 {
		t.Fatal("unbounded backlog")
	}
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
	if !errors.Is(overlap, driver.ErrBusy) || !errors.Is(res.err, execution.ErrIdentity) || !errors.Is(res.err, failure) || res.s == nil {
		t.Fatal(overlap, res.err)
	}
	if _, err := c.Open(t.Context(), r, "mem", req); !errors.Is(err, driver.ErrBusy) {
		t.Fatal(err)
	}
	if err := res.s.Close(); err != nil {
		t.Fatal(err)
	}
	if n := f.Counts(); n.Writers != 0 || n.MaxWriters != 1 || n.Created != 1 || n.NativeSends != 0 {
		t.Fatal(n)
	}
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
	if err := s.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, driver.ErrDeliveryUnknown) || !errors.Is(err, driver.ErrClosed) {
		t.Fatal(err)
	}
	if n := f.Counts(); n.Writers != 0 || n.NativeSends != 1 || n.AcceptedTurns != 0 || n.Stops != 1 {
		t.Fatal(n)
	}
}

func TestMultiBackendControllerUnconfirmedRelease(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	failure := errors.New("release not confirmed")
	r := registry(t, wrap{f, func(b driver.Binding) driver.Binding {
		return &probeBinding{Binding: b, events: make(chan driver.Event), source: b.Source(), failure: failure}
	}})
	var c execution.Controller
	s := open(t, &c, r, 1)
	if err := s.Close(); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if _, err := c.Open(t.Context(), r, "mem", driver.OpenRequest{CWD: "workspace", Epoch: 2}); !errors.Is(err, driver.ErrBusy) {
		t.Fatal(err)
	}
	if rec, err := s.Send(t.Context(), driver.Input{OperationID: "late", Text: "no"}); rec.State != driver.NotWritten || !errors.Is(err, driver.ErrClosed) {
		t.Fatal(rec, err)
	}
	if n := f.Counts(); n.Writers != 1 || n.MaxWriters != 1 || n.NativeSends != 0 {
		t.Fatal(n)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if n := f.Counts(); n.Writers != 0 {
		t.Fatal(n)
	}
}
