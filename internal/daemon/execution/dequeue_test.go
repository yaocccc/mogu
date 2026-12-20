package execution_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/require"
)

type dequeueBinding struct {
	driver.Binding
	dequeue func(context.Context) (driver.QueueSnapshot, error)
}

func (b dequeueBinding) Dequeue(ctx context.Context) (driver.QueueSnapshot, error) {
	return b.dequeue(ctx)
}

func TestDequeueActions(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	var c execution.Controller
	caps := driver.Capabilities{Dequeue: true}
	s := open(t, &c, registry(t, f), 1)
	require.That(t, !s.Actions(caps).Dequeue, "missing native interface")
	_, err := s.Dequeue(t.Context())
	require.That(t, err == driver.ErrUnavailable, err)
	require.NoError(t, s.Close())
	s = open(t, &c, registry(t, wrap{f, func(b driver.Binding) driver.Binding {
		return dequeueBinding{b, func(context.Context) (driver.QueueSnapshot, error) {
			return driver.QueueSnapshot{Steering: []string{"a", "b"}, FollowUp: []string{"next"}}, nil
		}}
	}}), 2)
	require.That(t, !s.Actions(driver.Capabilities{}).Dequeue, "exceeded ceiling")
	require.That(t, s.Actions(caps).Dequeue, "live dequeuer denied")
	q, err := s.Dequeue(t.Context())
	require.That(t, err == nil && slices.Equal(q.Steering, []string{"a", "b"}) && slices.Equal(q.FollowUp, []string{"next"}), q, err)
	require.NoError(t, s.Close())
	require.That(t, !s.Actions(caps).Dequeue, "stale grant")
	_, err = s.Dequeue(t.Context())
	require.That(t, err == driver.ErrClosed, err)
}

func TestDequeueExcludesSends(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	entered, release := make(chan struct{}), make(chan struct{})
	f.Plan("send", drivertest.Script{BeforeWrite: drivertest.Gate{Entered: entered, Release: release}})
	var c execution.Controller
	var s *execution.Session
	calls := 0
	s = open(t, &c, registry(t, wrap{f, func(b driver.Binding) driver.Binding {
		return dequeueBinding{b, func(ctx context.Context) (driver.QueueSnapshot, error) {
			calls++
			r, err := s.Send(ctx, driver.Input{OperationID: "during", Text: "blocked"})
			require.That(t, r.State == driver.NotWritten && err == driver.ErrBusy, r, err)
			return driver.QueueSnapshot{Steering: []string{"partial"}}, driver.ErrDeliveryUnknown
		}}
	}}), 1)
	sent := make(chan error, 1)
	go func() {
		_, err := s.Send(t.Context(), driver.Input{OperationID: "send", Text: "once"})
		sent <- err
	}()
	<-entered
	_, err := s.Dequeue(t.Context())
	close(release)
	require.NoError(t, <-sent)
	require.That(t, err == driver.ErrBusy && calls == 0, calls, err)
	q, err := s.Dequeue(t.Context())
	require.That(t, err == driver.ErrDeliveryUnknown && q.Steering == nil && q.FollowUp == nil, q, err)
	require.That(t, calls == 1 && f.Counts().NativeSends == 1, calls, f.Counts())
}

func TestDequeueDiscardsRetiredReply(t *testing.T) {
	f := drivertest.New(drivertest.Config{})
	var c execution.Controller
	var s *execution.Session
	s = open(t, &c, registry(t, wrap{f, func(b driver.Binding) driver.Binding {
		return dequeueBinding{b, func(context.Context) (driver.QueueSnapshot, error) {
			require.NoError(t, f.Emit(b, driver.Event{Kind: driver.BindingExited}))
			for range s.Events() {
			}
			return driver.QueueSnapshot{Steering: []string{"old"}, FollowUp: []string{}}, nil
		}}
	}}), 1)
	q, err := s.Dequeue(t.Context())
	require.That(t, errors.Is(err, driver.ErrClosed) && errors.Is(err, driver.ErrDeliveryUnknown), err)
	require.That(t, q.Steering == nil && q.FollowUp == nil, q)
}
