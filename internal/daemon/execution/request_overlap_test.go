package execution_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/execution"
	"github.com/yaocccc/mogu/internal/require"
)

func overlapSession(t *testing.T, done map[string]chan driver.RequestOutcome) (*execution.Session, *stubRequestBinding) {
	t.Helper()
	d := &stubRequestDriver{}
	r, err := driver.NewRegistry(driver.Instance{ID: "mem", Kind: "req", Driver: d, Health: driver.Ready, Capabilities: driver.Capabilities{Steer: true}})
	require.NoError(t, err)
	s := open(t, new(execution.Controller), r, 1)
	d.binding.nextResult = func(_ context.Context, in driver.Input, written chan<- struct{}) (driver.RequestSubmission, error) {
		close(written)
		if ch := done[in.OperationID]; ch != nil {
			return driver.RequestSubmission{State: driver.RequestPending, Done: ch}, nil
		}
		return driver.RequestSubmission{State: driver.RequestRejected}, errors.New("rejected")
	}
	return s, d.binding
}

func startPending(t *testing.T, s *execution.Session, op, intent string) <-chan driver.RequestOutcome {
	t.Helper()
	sub, err := s.StartRequestAdmitted(t.Context(), driver.Input{OperationID: op, Intent: intent}, nil)
	require.That(t, err == nil && sub.State == driver.RequestPending && sub.Done != nil, op, sub, err)
	return sub.Done
}

func expectRequestBusy(t *testing.T, s *execution.Session, op, intent string) {
	t.Helper()
	ready := make(chan struct{})
	sub, err := s.StartRequestAdmitted(t.Context(), driver.Input{OperationID: op, Intent: intent}, ready)
	require.That(t, errors.Is(err, driver.ErrBusy) && sub.State == driver.RequestNotWritten, op, sub, err)
	<-ready
}

func TestRequestRunnerOverlap(t *testing.T) {
	a, b := make(chan driver.RequestOutcome, 1), make(chan driver.RequestOutcome, 1)
	s, binding := overlapSession(t, map[string]chan driver.RequestOutcome{"a": a, "b": b})
	first := startPending(t, s, "a", "next")
	expectRequestBusy(t, s, "a", "steer")
	second := startPending(t, s, "b", "steer")
	expectRequestBusy(t, s, "c", "steer")
	expectRequestBusy(t, s, "c", "next")
	_, err := s.Send(t.Context(), driver.Input{OperationID: "c", Intent: "steer"})
	require.That(t, errors.Is(err, driver.ErrBusy), err)
	require.That(t, errors.Is(s.Compact(t.Context(), ""), driver.ErrBusy))
	require.That(t, len(binding.startedCh) == 2 && (<-binding.startedCh).OperationID == "a" && (<-binding.startedCh).OperationID == "b")

	// A terminal steer frees just one slot. Immediate failure in that slot
	// must not displace or finish the original prompt.
	want := driver.RequestOutcome{State: driver.Accepted, Outcome: driver.TurnCompleted}
	b <- want
	require.That(t, <-second == want)
	expectRequestBusy(t, s, "c", "next")
	sub, err := s.StartRequestAdmitted(t.Context(), driver.Input{OperationID: "c", Intent: "steer"}, nil)
	require.That(t, sub.State == driver.RequestRejected && err != nil, sub, err)
	expectRequestBusy(t, s, "d", "next")
	if _, ok := s.RequestOutcome("b"); ok {
		t.Fatal("retained a verdict after reusing the slot")
	}
	a <- want
	require.That(t, <-first == want)
	out, ok := s.RequestOutcome("c")
	require.That(t, ok && out.State == driver.Rejected, out)
	startPending(t, s, "a", "next")
	for _, op := range []string{"a", "c"} {
		if _, ok := s.RequestOutcome(op); ok {
			t.Fatalf("stale verdict for %s", op)
		}
	}
}

func TestRequestRunnerOverlapStopBarrier(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := make(chan driver.RequestOutcome, 1), make(chan driver.RequestOutcome, 1)
		s, binding := overlapSession(t, map[string]chan driver.RequestOutcome{"a": a})
		first := startPending(t, s, "a", "next")
		write := make(chan struct{})
		binding.nextResult = func(_ context.Context, _ driver.Input, written chan<- struct{}) (driver.RequestSubmission, error) {
			<-write
			close(written)
			return driver.RequestSubmission{State: driver.RequestPending, Done: b}, nil
		}
		ready := make(chan struct{})
		submitted := make(chan driver.RequestSubmission, 1)
		go func() {
			sub, _ := s.StartRequestAdmitted(t.Context(), driver.Input{OperationID: "b", Intent: "steer"}, ready)
			submitted <- sub
		}()
		<-ready
		synctest.Wait()
		require.That(t, len(submitted) == 0 && len(binding.startedCh) == 2, "steer did not enter write")
		a <- driver.RequestOutcome{State: driver.Accepted, Outcome: driver.TurnCompleted}
		require.That(t, (<-first).State == driver.Accepted)
		expectRequestBusy(t, s, "c", "steer")

		checking, check := make(chan struct{}), make(chan struct{})
		stopped := make(chan error, 1)
		go func() {
			stopped <- s.StopChecked(t.Context(), func() (execution.StopTarget, error) {
				close(checking)
				<-check
				return execution.StopTarget{Operation: "b"}, nil
			})
		}()
		synctest.Wait()
		select {
		case <-checking:
			t.Error("stop crossed the newer write barrier")
		default:
		}
		close(write)
		<-checking
		sub := <-submitted
		require.That(t, sub.State == driver.RequestPending)
		expectRequestBusy(t, s, "c", "steer")
		close(check)
		require.NoError(t, <-stopped)
		require.That(t, <-binding.stopCh == "b")
		expectRequestBusy(t, s, "c", "next")
		out, ok := s.InterruptRequest("b")
		require.That(t, ok && errors.Is(out.Err, driver.ErrClosed) && <-sub.Done == out, out)
	})
}

func TestRequestRunnerSettledBeforeSteerEOF(t *testing.T) {
	for _, mode := range []string{"pending", "immediate", "slot-reuse"} {
		t.Run(mode, func(t *testing.T) {
			a := make(chan driver.RequestOutcome, 1)
			s, binding := overlapSession(t, map[string]chan driver.RequestOutcome{"a": a, "b": make(chan driver.RequestOutcome)})
			first := startPending(t, s, "a", "next")
			want := driver.RequestOutcome{State: driver.Accepted, Outcome: driver.TurnCompleted}
			a <- want
			// The waiter has the callback ready, but the actor admits a steer
			// and processes EOF before it gets to that callback.
			require.That(t, <-first == want)
			op, state := "c", driver.Rejected
			if mode != "pending" {
				sub, err := s.StartRequestAdmitted(t.Context(), driver.Input{OperationID: op, Intent: "steer"}, nil)
				require.That(t, err != nil && sub.State == driver.RequestRejected, sub, err)
				if mode == "slot-reuse" {
					s.ReleaseRequestOutcome(op)
					_, retained := s.RequestOutcome(op)
					require.That(t, !retained, "retained immediate failure")
				}
			}
			if mode != "immediate" {
				op, state = "b", driver.Unknown
				startPending(t, s, op, "steer")
			}
			require.NoError(t, binding.Close())
			_, open := <-s.Events()
			require.That(t, !open)
			out, ok := s.InterruptRequest("a")
			require.That(t, ok && out == want, "lost settled prompt", out)
			out, ok = s.InterruptRequest(op)
			require.That(t, ok && out.State == state, out)
		})
	}
}

func TestRequestRunnerOverlapExit(t *testing.T) {
	for _, mode := range []string{"eof", "close", "interrupt"} {
		t.Run(mode, func(t *testing.T) {
			a, b := make(chan driver.RequestOutcome, 1), make(chan driver.RequestOutcome, 1)
			s, binding := overlapSession(t, map[string]chan driver.RequestOutcome{"a": a, "b": b})
			first := startPending(t, s, "a", "next")
			second := startPending(t, s, "b", "steer")
			want := driver.RequestOutcome{State: driver.Accepted, Outcome: driver.TurnInterrupted}
			if mode == "interrupt" {
				out, ok := s.InterruptRequest("a")
				require.That(t, ok && errors.Is(out.Err, driver.ErrClosed), out)
				expectRequestBusy(t, s, "c", "next")
			}
			b <- want
			switch mode {
			case "eof":
				require.NoError(t, binding.Close())
				_, open := <-s.Events()
				require.That(t, !open)
			case "close":
				require.NoError(t, s.Close())
			case "interrupt":
				out, ok := s.InterruptRequest("b")
				require.That(t, ok && out == want, out)
			}
			outA, okA := s.RequestOutcome("a")
			outB, okB := s.RequestOutcome("b")
			require.That(t, okA && outA.State == driver.Unknown && errors.Is(outA.Err, driver.ErrClosed), outA)
			require.That(t, okB && outB == want, outB)
			require.That(t, <-first == outA && <-second == outB)
		})
	}
}
