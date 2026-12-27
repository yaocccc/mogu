// Package drivertest provides backend-neutral conformance checks and a programmable
// in-memory driver. It is test support; the daemon must not register it by default.
package drivertest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

// Fixture must supply a private native session whose current leaf contains Text.
// Missing is a well-formed but absent native identity in the fixture namespace.
// HoldAck optionally prepares an input whose native write completes while its
// acknowledgement stays blocked until Stop (or release) runs, allowing
// RunContract to verify WriteBarrier closes written before waiting for ACK.
// Each invocation owns its storage and cleanup (including adapter processes).
// No test depends on a specific native ID format or transport.
type Fixture struct {
	Driver       driver.Driver
	Key, Missing driver.NativeKey
	CWD, Text    string
	HoldAck      func(*testing.T) (in driver.Input, release func())
}

// RunContract exercises the same public behavior against every adapter fixture.
func RunContract(t *testing.T, fixture func(*testing.T) Fixture) {
	t.Helper()
	t.Run("cold-open-send-stop", func(t *testing.T) {
		f := fixture(t)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		ns := f.Driver.Namespace()
		if ns == "" || ns != f.Key.Namespace || ns != f.Missing.Namespace {
			t.Fatalf("unstable or empty namespace: driver=%q key=%q missing=%q", ns, f.Key.Namespace, f.Missing.Namespace)
		}
		h, err := f.Driver.ReadHistory(ctx, f.Key, driver.Span{})
		if err != nil {
			t.Fatal(err)
		}
		if len(h.Records) == 0 || h.Records[len(h.Records)-1].Text != f.Text || h.Through == "" || h.Fingerprint == "" {
			t.Fatal("seed leaf not visible")
		}
		b, err := f.Driver.Open(ctx, driver.OpenRequest{CWD: f.CWD, Resume: &f.Key, Epoch: 1})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := b.Close(); err != nil {
				t.Error(err)
			}
		})
		if b.Source().Key != f.Key || b.Source().Epoch != 1 {
			t.Fatal("wrong binding identity")
		}
		var lastSeq uint64
		select {
		case e, ok := <-b.Events():
			if !ok || e.Kind != driver.IdentityReady || e.Source != b.Source() || e.Seq == 0 {
				t.Fatalf("initial event: ok=%v event=%+v", ok, e)
			}
			lastSeq = e.Seq
		case <-ctx.Done():
			t.Fatalf("waiting for initial IdentityReady: %v", ctx.Err())
		}
		if checker, ok := b.(driver.IdleChecker); ok {
			idle, err := checker.ConfirmIdle(ctx)
			if err != nil || !idle {
				t.Fatalf("idle before send: idle=%v err=%v", idle, err)
			}
		}
		if reader, ok := b.(driver.LiveHistoryReader); ok {
			live, err := reader.ReadLiveHistory(ctx, "")
			if err != nil {
				t.Fatalf("ReadLiveHistory: %v", err)
			}
			if live.Through != h.Through || len(live.Records) == 0 || live.Records[len(live.Records)-1].Text != f.Text {
				t.Fatalf("live history mismatch: got %+v want through=%q text=%q", live, h.Through, f.Text)
			}
		}
		if liveCatalog, ok := b.(driver.LiveCatalog); ok {
			rows, err := liveCatalog.LiveModels(ctx, nil)
			if err != nil {
				t.Fatalf("LiveModels: %v", err)
			}
			assertValidRouteModels(t, "LiveModels", rows)
		}
		in := driver.Input{OperationID: "contract-op", Text: "hello"}
		if rr, ok := b.(driver.RequestRunner); ok {
			written := make(chan struct{})
			sub, err := rr.StartRequest(ctx, in, written)
			if err != nil || sub.State != driver.RequestPending || sub.Done == nil {
				t.Fatalf("StartRequest: state=%v done=%v err=%v", sub.State, sub.Done != nil, err)
			}
			select {
			case <-written:
			default:
				t.Fatal("StartRequest returned without closing write barrier")
			}
			select {
			case out, ok := <-sub.Done:
				if !ok || out.State != driver.Accepted || out.Err != nil {
					t.Fatalf("StartRequest outcome: ok=%v out=%+v", ok, out)
				}
				switch out.Outcome {
				case driver.NoTurnEvidence, driver.TurnCompleted, driver.TurnFailed, driver.TurnInterrupted:
				default:
					t.Fatalf("invalid StartRequest outcome: %+v", out)
				}
			case <-ctx.Done():
				t.Fatalf("waiting for StartRequest outcome: %v", ctx.Err())
			}
		} else {
			var r driver.Receipt
			if wb, ok := b.(driver.WriteBarrier); ok {
				written := make(chan struct{})
				r, err = wb.SendWritten(ctx, in, written)
				select {
				case <-written:
				default:
					t.Fatal("SendWritten returned without closing write barrier")
				}
			} else {
				r, err = b.Send(ctx, in)
			}
			if err != nil || r.State != driver.Accepted {
				t.Fatalf("send: %v, %v", r.State, err)
			}
			if !driver.ValidReceiptToken(r.TurnID) {
				t.Fatal("accepted send returned an unrecordable turn ID")
			}
			var policy driver.ExecutionPolicy
			if ep, ok := f.Driver.(driver.ExecutionPolicyProvider); ok {
				policy = ep.ExecutionPolicy()
			}
			if policy.SpontaneousRuns {
				_, marked := b.(driver.TurnWatermarker)
				if !policy.UnkeyedTurns || r.TurnID != "" || !marked {
					t.Fatal("spontaneous runs require unkeyed receipts and driver.TurnWatermarker")
				}
			}
			switch r.Disposition {
			case driver.Handled:
			case driver.Started:
				if !policy.UnkeyedTurns && r.TurnID == "" {
					t.Fatalf("keyed accepted send missing TurnID: %+v", r)
				}
				if policy.UnkeyedTurns {
					if _, ok := b.(driver.IdleChecker); !ok {
						t.Fatal("unkeyed turns require binding to implement driver.IdleChecker")
					}
				}
			default:
				t.Fatalf("accepted send missing disposition: %+v", r)
			}
		}
		if err := b.Stop(ctx); err != nil {
			t.Fatal(err)
		}
		if err := b.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
		assertClosedEvents(t, b, lastSeq)
		if err := b.Close(); err != nil {
			t.Fatalf("second close: %v", err)
		}
	})
	t.Run("create-close", func(t *testing.T) {
		f := fixture(t)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		b, err := f.Driver.Open(ctx, driver.OpenRequest{CWD: f.CWD, Epoch: 2})
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		if b.Source().Key == f.Key || b.Source().Key.ID == "" || b.Source().Key.Namespace != f.Driver.Namespace() || b.Source().Epoch != 2 {
			t.Fatal("create did not allocate a new identity in driver namespace")
		}
		var lastSeq uint64
		select {
		case e, ok := <-b.Events():
			if !ok || e.Kind != driver.IdentityReady || e.Source != b.Source() || e.Seq == 0 {
				t.Fatalf("initial event: ok=%v event=%+v", ok, e)
			}
			lastSeq = e.Seq
		case <-ctx.Done():
			t.Fatalf("waiting for initial IdentityReady: %v", ctx.Err())
		}
		if err := b.Close(); err != nil {
			t.Fatal(err)
		}
		assertClosedEvents(t, b, lastSeq)
		if err := b.Close(); err != nil {
			t.Fatalf("second close: %v", err)
		}
		r, err := b.Send(ctx, driver.Input{OperationID: "closed-op", Text: "not sent"})
		if err == nil || r.State != driver.NotWritten {
			t.Fatalf("send after close: %v, %v", r.State, err)
		}
		if rr, ok := b.(driver.RequestRunner); ok {
			written := make(chan struct{})
			sub, err := rr.StartRequest(ctx, driver.Input{OperationID: "closed-request", Text: "not sent"}, written)
			if err == nil || sub.State != driver.RequestNotWritten {
				t.Fatalf("StartRequest after close: %v, %v", sub.State, err)
			}
			select {
			case <-written:
			default:
				t.Fatal("StartRequest after close did not close write barrier")
			}
		}
		if wb, ok := b.(driver.WriteBarrier); ok {
			written := make(chan struct{})
			r, err = wb.SendWritten(ctx, driver.Input{OperationID: "closed-barrier", Text: "not sent"}, written)
			if err == nil || r.State != driver.NotWritten {
				t.Fatalf("SendWritten after close: %v, %v", r.State, err)
			}
			select {
			case <-written:
			default:
				t.Fatal("SendWritten after close did not close write barrier")
			}
		}
		if err := b.Stop(ctx); err == nil {
			t.Fatal("stop after close succeeded")
		}
		if checker, ok := b.(driver.IdleChecker); ok {
			if idle, err := checker.ConfirmIdle(ctx); idle || err == nil {
				t.Fatalf("ConfirmIdle after close: idle=%v err=%v", idle, err)
			}
		}
		if reader, ok := b.(driver.LiveHistoryReader); ok {
			if _, err := reader.ReadLiveHistory(ctx, ""); err == nil {
				t.Fatal("ReadLiveHistory after close succeeded")
			}
		}
		if liveCatalog, ok := b.(driver.LiveCatalog); ok {
			if _, err := liveCatalog.LiveModels(ctx, nil); err == nil {
				t.Fatal("LiveModels after close succeeded")
			}
		}
	})
	t.Run("missing-cold-session", func(t *testing.T) {
		f := fixture(t)
		ctx := t.Context()
		_, err := f.Driver.ReadHistory(ctx, f.Missing, driver.Span{})
		if !errors.Is(err, driver.ErrNotFound) {
			t.Fatalf("missing session: %v", err)
		}
	})
	t.Run("cold-reads", func(t *testing.T) {
		f := fixture(t)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		ns := f.Driver.Namespace()
		if ns == "" {
			t.Fatal("Driver.Namespace must be non-empty")
		}
		found := false
		cursor := ""
		for page := 0; page < 100; page++ {
			p, err := f.Driver.Discover(ctx, cursor)
			if err != nil {
				t.Fatalf("Discover: %v", err)
			}
			for _, e := range p.Entries {
				if e.Key.Namespace != ns {
					t.Fatalf("discovered namespace mismatch: got %q want %q", e.Key.Namespace, ns)
				}
				if e.Key == f.Key {
					if e.CWD != f.CWD {
						t.Fatalf("discovered CWD mismatch: got %q want %q", e.CWD, f.CWD)
					}
					found = true
				}
			}
			if p.Next == "" {
				break
			}
			if p.Next == cursor {
				t.Fatalf("Discover repeated cursor %q", cursor)
			}
			cursor = p.Next
		}
		if !found {
			t.Fatalf("Discover did not report seed key %+v", f.Key)
		}
		models, err := f.Driver.Models(ctx, f.CWD)
		if err != nil {
			t.Fatalf("Models: %v", err)
		}
		assertValidRouteModels(t, "Models", models)
		h, err := f.Driver.ReadHistory(ctx, f.Key, driver.Span{})
		if err != nil {
			t.Fatalf("ReadHistory: %v", err)
		}
		fixed, err := f.Driver.ReadHistory(ctx, f.Key, driver.Span{Through: h.Through, Fingerprint: h.Fingerprint})
		if err != nil {
			t.Fatalf("ReadHistory(fixed): %v", err)
		}
		if fixed.Through != h.Through || fixed.Fingerprint != h.Fingerprint {
			t.Fatalf("ReadHistory(fixed) mismatch: got through=%q fp=%q want through=%q fp=%q", fixed.Through, fixed.Fingerprint, h.Through, h.Fingerprint)
		}
		if _, err := f.Driver.ReadHistory(ctx, f.Key, driver.Span{Through: h.Through, Fingerprint: "stale-fingerprint"}); !errors.Is(err, driver.ErrHistory) {
			t.Fatalf("ReadHistory(stale fingerprint): %v", err)
		}
		if _, err := f.Driver.ReadHistory(ctx, f.Key, driver.Span{Fingerprint: h.Fingerprint}); !errors.Is(err, driver.ErrHistory) {
			t.Fatalf("ReadHistory(fingerprint without through): %v", err)
		}
		canceled, stop := context.WithCancel(ctx)
		stop()
		if _, err := f.Driver.ReadHistory(canceled, f.Key, driver.Span{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("ReadHistory with canceled context: %v", err)
		}
		if _, err := f.Driver.Discover(canceled, ""); !errors.Is(err, context.Canceled) {
			t.Fatalf("Discover with canceled context: %v", err)
		}
		if _, err := f.Driver.Models(canceled, f.CWD); !errors.Is(err, context.Canceled) {
			t.Fatalf("Models with canceled context: %v", err)
		}
	})
	t.Run("write-barrier", func(t *testing.T) {
		f := fixture(t)
		if f.HoldAck == nil {
			return
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		b, err := f.Driver.Open(ctx, driver.OpenRequest{CWD: f.CWD, Resume: &f.Key, Epoch: 3})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := b.Close(); err != nil {
				t.Error(err)
			}
		})
		var lastSeq uint64
		select {
		case e, ok := <-b.Events():
			if !ok || e.Kind != driver.IdentityReady || e.Source != b.Source() || e.Seq == 0 {
				t.Fatalf("initial event: ok=%v event=%+v", ok, e)
			}
			lastSeq = e.Seq
		case <-ctx.Done():
			t.Fatalf("waiting for initial IdentityReady: %v", ctx.Err())
		}
		in, release := f.HoldAck(t)
		if err := VerifyWriteBarrier(ctx, b, in, release); err != nil {
			t.Fatal(err)
		}
		if err := b.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
		assertClosedEvents(t, b, lastSeq)
		if err := b.Close(); err != nil {
			t.Fatalf("second close: %v", err)
		}
	})
}

// VerifyWriteBarrier verifies that b implements driver.RequestRunner or
// driver.WriteBarrier, closes written before waiting for its native terminal
// response or acknowledgement, allows Stop to execute while still blocked, and
// resolves to Accepted once released.
func VerifyWriteBarrier(ctx context.Context, b driver.Binding, in driver.Input, release func()) error {
	released := false
	unlock := func() {
		if !released && release != nil {
			released = true
			release()
		}
	}
	defer unlock()
	if rr, ok := b.(driver.RequestRunner); ok {
		written := make(chan struct{})
		sub, err := rr.StartRequest(ctx, in, written)
		if err != nil || sub.State != driver.RequestPending || sub.Done == nil {
			return fmt.Errorf("StartRequest before release: state=%v done=%v err=%v", sub.State, sub.Done != nil, err)
		}
		select {
		case <-written:
		default:
			return errors.New("StartRequest returned without closing write barrier")
		}
		select {
		case out, ok := <-sub.Done:
			return fmt.Errorf("StartRequest finished before release: ok=%v out=%+v", ok, out)
		default:
		}
		if err := b.Stop(ctx); err != nil {
			return fmt.Errorf("Stop before request completion: %w", err)
		}
		unlock()
		select {
		case out, ok := <-sub.Done:
			if !ok || out.State != driver.Accepted || out.Err != nil {
				return fmt.Errorf("StartRequest after release: ok=%v out=%+v", ok, out)
			}
			return nil
		case <-ctx.Done():
			return fmt.Errorf("StartRequest did not finish after release: %w", ctx.Err())
		}
	}
	wb, ok := b.(driver.WriteBarrier)
	if !ok {
		return errors.New("binding does not implement driver.WriteBarrier or driver.RequestRunner")
	}
	written := make(chan struct{})
	type outcome struct {
		r   driver.Receipt
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		r, err := wb.SendWritten(ctx, in, written)
		done <- outcome{r, err}
	}()
	select {
	case <-written:
	case res := <-done:
		return fmt.Errorf("SendWritten returned before closing write barrier: state=%v err=%v", res.r.State, res.err)
	case <-ctx.Done():
		return fmt.Errorf("write barrier waited for acknowledgement: %w", ctx.Err())
	}
	select {
	case res := <-done:
		return fmt.Errorf("SendWritten returned before acknowledgement was released: state=%v err=%v", res.r.State, res.err)
	default:
	}
	if err := b.Stop(ctx); err != nil {
		return fmt.Errorf("Stop before acknowledgement: %w", err)
	}
	unlock()
	var res outcome
	select {
	case res = <-done:
	case <-ctx.Done():
		return fmt.Errorf("SendWritten did not finish after release: %w", ctx.Err())
	}
	if res.err != nil || res.r.State != driver.Accepted {
		return fmt.Errorf("SendWritten after barrier: state=%v err=%v", res.r.State, res.err)
	}
	switch res.r.Disposition {
	case driver.Handled:
		return nil
	case driver.Started:
		if res.r.TurnID == "" {
			if _, ok := b.(driver.IdleChecker); !ok {
				return fmt.Errorf("accepted SendWritten without TurnID requires driver.IdleChecker: %+v", res.r)
			}
		}
		return nil
	default:
		return fmt.Errorf("accepted SendWritten missing disposition: %+v", res.r)
	}
}

// assertClosedEvents verifies that Close closed Events before returning and
// that every buffered event retains this binding's Source and monotonic Seq.
func assertClosedEvents(t *testing.T, b driver.Binding, lastSeq uint64) {
	t.Helper()
	src := b.Source()
	for {
		select {
		case e, ok := <-b.Events():
			if !ok {
				return
			}
			if e.Source != src || e.Seq <= lastSeq {
				t.Fatalf("invalid event attribution or order: prev=%d event=%+v wantSource=%+v", lastSeq, e, src)
			}
			if e.Kind == driver.TurnEnded {
				switch e.Outcome {
				case driver.NoTurnEvidence, driver.TurnCompleted, driver.TurnFailed, driver.TurnInterrupted:
				default:
					t.Fatalf("invalid TurnEnded outcome: %+v", e)
				}
			}
			lastSeq = e.Seq
		default:
			t.Fatal("Events channel remained open after Close returned")
		}
	}
}

func assertValidRouteModels(t *testing.T, label string, rows []driver.RouteModel) {
	t.Helper()
	type modelID struct{ provider, id string }
	seen := make(map[modelID]bool, len(rows))
	for _, m := range rows {
		if m.ID == "" {
			t.Fatalf("%s returned empty model ID: %+v", label, m)
		}
		k := modelID{m.Provider, m.ID}
		if seen[k] {
			t.Fatalf("%s returned duplicate model %+v", label, k)
		}
		seen[k] = true
	}
}
