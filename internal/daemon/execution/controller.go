// Package execution owns one actor's native writer. It does not own durable
// selection, operations or the UI projection. Call blocking methods off-actor;
// post their results with the Session they used, not the current Session.
package execution

import (
	"context"
	"errors"
	"maps"
	"sync"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

var (
	ErrStaleOperation = errors.New("stop target changed")
	ErrEpoch          = errors.New("binding epoch must increase")
	ErrIdentity       = errors.New("unexpected native binding identity")
)

// Controller's zero value is ready to use. Keep one per execution owner,
// across replacements. Native-store locking across controllers is the adapter's
// responsibility. Unconfirmed cleanup keeps this writer slot reserved.
type Controller struct {
	mu      sync.Mutex
	current *Session
	epoch   uint64
}

// Open reserves before calling the adapter, without holding a lock across IO.
// Each acquisition attempt consumes its epoch. ctx bounds the acquisition, not
// the lifetime of a successful binding. On failure with a non-nil Session,
// cleanup was not confirmed: retry Close on that Session (no sends allowed).
func (c *Controller) Open(ctx context.Context, r *driver.Registry, instance string, req driver.OpenRequest) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	i, err := r.Writer(instance)
	if err != nil {
		return nil, err
	}
	ns := i.Driver.Namespace()
	if ns == "" || req.Resume != nil && (req.Resume.Kind != i.Kind || req.Resume.Namespace != ns) {
		return nil, ErrIdentity
	}
	c.mu.Lock()
	if c.current != nil {
		c.mu.Unlock()
		return nil, driver.ErrBusy
	}
	if req.Epoch <= c.epoch {
		c.mu.Unlock()
		return nil, ErrEpoch
	}
	s := &Session{owner: c, done: make(chan struct{}), pumpDone: make(chan struct{}), events: make(chan driver.Event, 32)}
	c.current, c.epoch = s, req.Epoch
	c.mu.Unlock()

	s.policy = i.ExecutionPolicy()
	b, err := i.Driver.Open(ctx, req)
	if b == nil {
		c.release(s)
		if err == nil {
			err = errors.New("driver opened without returning a binding")
		}
		return nil, err
	}
	s.binding, s.source = b, b.Source()
	partial := err != nil
	key := s.source.Key
	if s.source.Epoch != req.Epoch || key.Kind != i.Kind || key.Namespace != ns || key.ID == "" ||
		req.Resume != nil && key != *req.Resume {
		// An unknown identity must fence the instance, not an unrelated key.
		s.source = driver.Source{Epoch: req.Epoch}
		if !partial {
			err = ErrIdentity
		}
	}
	var in <-chan driver.Event
	if err == nil {
		in = b.Events()
		if in == nil {
			err = errors.New("driver binding has no event stream")
		} else {
			err = ctx.Err()
		}
	}
	if err != nil {
		// A failed open owns cleanup, not the binding's optional capabilities.
		// In particular, don't advertise live models or idle probes to the actor.
		s.binding = struct{ driver.Binding }{b}
		close(s.events)
		close(s.pumpDone)
		if partial {
			// The adapter already tried Close. Transfer its cleanup debt
			// without waiting a second timeout or exposing any operations.
			s.closing = true
			close(s.done)
			return s, err
		}
		if closeErr := s.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
			if !driver.BindingReleased(closeErr) {
				return s, err
			}
		}
		return nil, err
	}
	if s.CanStartRequest() {
		s.activeReq = make(map[string]*activeRequest)
		s.reqOut = make(map[string]driver.RequestOutcome)
	}
	go s.forward(in)
	return s, nil
}

func (c *Controller) release(s *Session) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current == s {
		c.current = nil
	}
}

// Session is a generation-specific handle. A stale handle can never submit to
// or release its replacement. Events has one reader (the actor), not one
// reader per client; queued events retain their Source after Close.
type Session struct {
	owner          *Controller
	binding        driver.Binding
	source         driver.Source
	policy         driver.ExecutionPolicy
	events         chan driver.Event
	done, pumpDone chan struct{}

	closeMu    sync.Mutex // serializes native cleanup attempts and their verdict
	released   bool
	releaseErr error // immutable after release, including for a joining shutdown

	mu                sync.Mutex
	closing, ended    bool
	sending, stopping bool
	writeDone         chan struct{} // admitted Send's write barrier; nil if unsupported
	activeReq         map[string]*activeRequest
	reqOut            map[string]driver.RequestOutcome // settled, awaiting actor consumption
	ops               sync.WaitGroup
}

// Only installed after StartRequest returns a terminal channel. EOF asks the
// sole reader to drain a ready verdict, never to wait for the adapter.
type activeRequest struct {
	exit, published chan struct{}
	out             driver.RequestOutcome // immutable once published closes
}

// EOF and a forced close may coincide. Only the local reader can receive
// exit; it never waits for a native response once interrupted.
func (r *activeRequest) interrupt() {
	select {
	case r.exit <- struct{}{}:
		<-r.published
	case <-r.published:
	}
}

func (s *Session) awaitRequest(req *activeRequest, done <-chan driver.RequestOutcome) driver.RequestOutcome {
	select {
	case out, ok := <-done:
		if ok {
			return out
		}
		return driver.RequestOutcome{State: driver.Unknown, Err: driver.ErrDeliveryUnknown}
	case <-req.exit:
	case <-s.done:
	}
	select {
	case out, ok := <-done:
		if ok {
			return out
		}
	default:
	}
	return driver.RequestOutcome{State: driver.Unknown, Reason: "writer_closed", Err: errors.Join(driver.ErrDeliveryUnknown, driver.ErrClosed)}
}

// InterruptRequest preserves a ready verdict even when force-close precedes
// the event pump's EOF. An adapter still in StartRequest has no reader to join.
func (s *Session) InterruptRequest(op string) (driver.RequestOutcome, bool) {
	s.mu.Lock()
	req := s.activeReq[op]
	out, ok := s.reqOut[op]
	s.mu.Unlock()
	if req != nil {
		req.interrupt()
		// A new admission may already have retired this verdict.
		return req.out, true
	}
	return out, ok
}

// RequestOutcome reports an already-settled terminal RequestRunner outcome for
// op without blocking, allowing EOF handling to preserve a delivered verdict.
func (s *Session) RequestOutcome(op string) (driver.RequestOutcome, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out, ok := s.reqOut[op]
	return out, ok
}

// ReleaseRequestOutcome retires only the verdict consumed by the actor.
// The other callback may still be queued behind a new steer or EOF.
func (s *Session) ReleaseRequestOutcome(op string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.reqOut, op)
}

// Reserve an optional operation in the same critical section as the closing
// check. The caller pairs a successful reservation with ops.Done.
func capability[T any](s *Session) (T, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var zero T
	if s.closing || s.ended {
		return zero, driver.ErrClosed
	}
	binding, ok := s.binding.(T)
	if !ok {
		return zero, driver.ErrUnavailable
	}
	s.ops.Add(1)
	return binding, nil
}

func callCapability[T, R any](s *Session, fn func(T) (R, error)) (R, error) {
	b, err := capability[T](s)
	if err != nil {
		var zero R
		return zero, err
	}
	defer s.ops.Done()
	return fn(b)
}

func doCapability[T any](s *Session, fn func(T) error) error {
	b, err := capability[T](s)
	if err != nil {
		return err
	}
	defer s.ops.Done()
	return fn(b)
}

// Actions intersects the declared ceiling with this exact live binding.
// Never infer an action from a type assertion alone, or fall back to a cold
// driver when a live binding lacks the corresponding interface.
func (s *Session) Actions(c driver.Capabilities) driver.Capabilities {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.ended {
		return driver.Capabilities{}
	}
	_, fork := s.binding.(driver.Forker)
	_, compact := s.binding.(driver.Compactor)
	_, commands := s.binding.(driver.CommandSource)
	c.Fork = c.Fork && fork
	c.Compact = c.Compact && compact
	c.CompactInstructions = c.Compact && c.CompactInstructions
	c.Commands = c.Commands && commands
	return c
}

func (s *Session) Commands(ctx context.Context) ([]driver.Command, error) {
	return callCapability(s, func(b driver.CommandSource) ([]driver.Command, error) { return b.Commands(ctx) })
}

// CheckNext is a read-only idle check before settings or dispatch.
// An open binding without driver.NextChecker treats preflight as a no-op.
func (s *Session) CheckNext(ctx context.Context) error {
	b, err := capability[driver.NextChecker](s)
	if err != nil {
		if errors.Is(err, driver.ErrUnavailable) {
			return nil
		}
		return err
	}
	defer s.ops.Done()
	return b.CheckNext(ctx)
}

func (s *Session) CanConfirmIdle() bool { _, ok := s.binding.(driver.IdleChecker); return ok }
func (s *Session) ConfirmIdle(ctx context.Context) (bool, error) {
	return callCapability(s, func(p driver.IdleChecker) (bool, error) { return p.ConfirmIdle(ctx) })
}

// ConfirmSettlementIdle returns the turn sequence the actor must have
// processed before using this idle proof. A later edge can only delay it.
func (s *Session) ConfirmSettlementIdle(ctx context.Context) (uint64, error) {
	return callCapability(s, func(p driver.IdleChecker) (uint64, error) {
		idle, err := p.ConfirmIdle(ctx)
		if err != nil {
			return 0, err
		}
		if !idle {
			return 0, driver.ErrBusy
		}
		if !s.policy.SpontaneousRuns {
			return 0, nil
		}
		m, ok := p.(driver.TurnWatermarker)
		if !ok {
			return 0, driver.ErrUnavailable
		}
		return m.TurnWatermark(), nil
	})
}

// ConfirmRelease is stronger than the foreground proof used for settlement
// and admitting the next turn. Some writers own additional native work.
func (s *Session) ConfirmRelease(ctx context.Context) (bool, error) {
	return callCapability(s, func(p driver.IdleChecker) (bool, error) {
		if ok, err := p.ConfirmIdle(ctx); !ok || err != nil {
			return false, err
		}
		if guard, ok := p.(driver.BackgroundIdleChecker); ok {
			return guard.BackgroundIdle(ctx)
		}
		return true, nil
	})
}

// ReadLiveHistory authenticates the selected leaf while this generation owns
// its writer. Do not substitute a cold "latest" read if unsupported.
func (s *Session) ReadLiveHistory(ctx context.Context, after string) (driver.History, error) {
	return callCapability(s, func(r driver.LiveHistoryReader) (driver.History, error) { return r.ReadLiveHistory(ctx, after) })
}

// Fork reads an immutable prefix; it must not take the send or stop slot.
func (s *Session) Fork(ctx context.Context, req driver.ForkRequest) (driver.ForkResult, error) {
	if req.Key != s.source.Key {
		return driver.ForkResult{}, ErrIdentity
	}
	return callCapability(s, func(f driver.Forker) (driver.ForkResult, error) { return f.Fork(ctx, req) })
}

func (s *Session) CanLiveModels() bool {
	_, ok := s.binding.(driver.LiveCatalog)
	return ok
}

// LiveModels consults only the currently owned binding. It is not a reason to acquire a writer.
func (s *Session) LiveModels(ctx context.Context, display *driver.ModelList) ([]driver.RouteModel, error) {
	return callCapability(s, func(c driver.LiveCatalog) ([]driver.RouteModel, error) { return c.LiveModels(ctx, display) })
}

// Answer is generation-scoped but deliberately independent of Send's ACK
// and write barrier: a native server may ask for a decision before its ACK.
func (s *Session) Answer(ctx context.Context, a driver.Answer) error {
	if a.Source != s.source {
		return driver.ErrClosed
	}
	return doCapability(s, func(r driver.Responder) error { return r.Answer(ctx, a) })
}

func (s *Session) CanInitialLeaf() bool {
	_, ok := s.binding.(driver.InitialLeafProvider)
	return ok
}

// InitialLeaf is the native selection confirmed during this acquisition,
// never a claim that the branch has been persisted.
func (s *Session) InitialLeaf() string {
	if b, ok := s.binding.(driver.InitialLeafProvider); ok {
		return b.InitialLeaf()
	}
	return ""
}

// InitialState is an immutable display snapshot captured by Open. It never
// waits for backend I/O and belongs only to this writer generation.
func (s *Session) InitialState() *driver.StateUpdate {
	if b, ok := s.binding.(driver.InitialStateProvider); ok {
		return b.InitialState()
	}
	return nil
}

// UserCursors is an optional presentation-only view into one native turn.
func (s *Session) UserCursors(turn string) []string {
	if b, ok := s.binding.(driver.TurnUserProvider); ok {
		return b.UserCursors(turn)
	}
	return nil
}

// DelegationTools lists only the native names granted to this writer.
func (s *Session) DelegationTools() []string {
	if b, ok := s.binding.(driver.DelegationToolProvider); ok {
		return b.DelegationTools()
	}
	return nil
}

// ExecutionPolicy returns a copy of this generation's declaration.
func (s *Session) ExecutionPolicy() driver.ExecutionPolicy { return s.policy }

func (s *Session) Source() driver.Source       { return s.source }
func (s *Session) Events() <-chan driver.Event { return s.events }

// Active reports whether this writer generation has neither begun closing nor
// observed native exit.
func (s *Session) Active() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closing && !s.ended
}

func (s *Session) markEnded() {
	s.mu.Lock()
	s.ended = true
	requests := maps.Clone(s.activeReq)
	s.mu.Unlock()
	for _, req := range requests {
		req.interrupt()
	}
}

func (s *Session) forward(in <-chan driver.Event) {
	defer close(s.pumpDone)
	defer close(s.events)
	var last uint64
	for {
		select {
		case <-s.done:
			return
		case e, ok := <-in:
			if !ok {
				s.markEnded()
				return
			}
			if e.Source != s.source || e.Seq <= last {
				continue
			}
			last = e.Seq
			if e.Kind == driver.BindingExited {
				s.markEnded()
			}
			select {
			case <-s.done:
				return
			case s.events <- e:
			}
			if e.Kind == driver.BindingExited {
				return
			}
		}
	}
}

// Admission order is set under mu. Stop snapshots the admitted Send's gate;
// a later Send must not race a Stop that is already admitted.
func (s *Session) begin(ctx context.Context, active *bool, written chan struct{}, request *driver.Input) (<-chan struct{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.ended {
		return nil, driver.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.stopping {
		return nil, driver.ErrBusy
	}
	var wait <-chan struct{}
	if active == &s.sending {
		if s.sending || len(s.activeReq) >= 2 {
			return nil, driver.ErrBusy
		}
		// Only a distinct request-terminal steer may overlap a pending prompt.
		if len(s.activeReq) != 0 && (request == nil || request.Intent != "steer" || s.activeReq[request.OperationID] != nil) {
			return nil, driver.ErrBusy
		}
		if request != nil {
			// A steer can overlap one actor slot even after its RPC has
			// settled. The actor releases consumed results before admission;
			// bound the cache to two slots even for callers that don't.
			if request.Intent != "steer" || len(s.activeReq)+len(s.reqOut) >= 2 {
				clear(s.reqOut)
			} else {
				delete(s.reqOut, request.OperationID)
			}
		}
		s.writeDone = written
	} else if s.sending {
		if s.writeDone == nil {
			// No safe interruption point exposed by this binding.
			return nil, driver.ErrBusy
		}
		wait = s.writeDone
	}
	*active = true
	s.ops.Add(1)
	return wait, nil
}

func (s *Session) end(active *bool) {
	s.mu.Lock()
	*active = false
	if active == &s.sending {
		s.writeDone = nil
	}
	s.mu.Unlock()
	s.ops.Done()
}

// CanStartRequest reports whether this binding uses the request-terminal
// submission contract (driver.RequestRunner).
func (s *Session) CanStartRequest() bool {
	_, ok := s.binding.(driver.RequestRunner)
	return ok
}

// StartRequestAdmitted serializes native writes, not the wait for terminal
// replies. One steer may overlap a pending prompt. ready closes once the
// write barrier is installed or admission is rejected.
func (s *Session) StartRequestAdmitted(ctx context.Context, in driver.Input, ready chan<- struct{}) (driver.RequestSubmission, error) {
	signal := func() {
		if ready != nil {
			close(ready)
			ready = nil
		}
	}
	defer signal()
	op := in.OperationID
	if op == "" {
		return driver.RequestSubmission{State: driver.RequestNotWritten}, errors.New("missing operation ID")
	}
	runner, ok := s.binding.(driver.RequestRunner)
	if !ok {
		return driver.RequestSubmission{State: driver.RequestNotWritten}, driver.ErrUnavailable
	}
	written := make(chan struct{})
	if _, err := s.begin(ctx, &s.sending, written, &in); err != nil {
		return driver.RequestSubmission{State: driver.RequestNotWritten}, err
	}
	signal()
	sub, err := runner.StartRequest(ctx, in, written)
	// Ensure StopChecked can never deadlock even if an adapter returns
	// without closing written (on either pending or immediate paths).
	closeOnce(written)
	if err == nil && sub.State == driver.RequestPending && sub.Done != nil {
		req := &activeRequest{exit: make(chan struct{}, 1), published: make(chan struct{})}
		wrapped := make(chan driver.RequestOutcome, 1)
		s.mu.Lock()
		if s.ended {
			req.exit <- struct{}{} // EOF raced StartRequest; still allow InterruptRequest to join.
		}
		s.activeReq[op] = req
		s.sending, s.writeDone = false, nil
		s.mu.Unlock()
		go func() {
			defer s.ops.Done()
			req.out = normalizeRequestOutcome(s.awaitRequest(req, sub.Done))
			s.mu.Lock()
			delete(s.activeReq, op)
			s.reqOut[op] = req.out
			wrapped <- req.out
			close(wrapped)
			close(req.published)
			s.mu.Unlock()
		}()
		return driver.RequestSubmission{State: driver.RequestPending, Done: wrapped}, nil
	}
	out := normalizeRequestOutcome(driver.RequestOutcome{State: sub.State.ImmediateDelivery(), Err: err})
	s.mu.Lock()
	s.reqOut[op] = out
	s.sending, s.writeDone = false, nil
	s.mu.Unlock()
	s.ops.Done()
	if out.State == driver.Unknown {
		sub.State = driver.RequestUnknown
	}
	return driver.RequestSubmission{State: sub.State}, out.Err
}

func normalizeRequestOutcome(out driver.RequestOutcome) driver.RequestOutcome {
	switch out.State {
	case driver.Accepted:
		switch out.Outcome {
		case driver.TurnCompleted, driver.TurnFailed, driver.TurnInterrupted, driver.NoTurnEvidence:
			return out
		default:
			out.Outcome = driver.NoTurnEvidence
			return out
		}
	case driver.Rejected, driver.NotWritten:
		if out.Err == nil {
			out.Err = errors.New("input was not accepted")
		}
		return out
	default:
		out.State = driver.Unknown
		if !errors.Is(out.Err, driver.ErrDeliveryUnknown) {
			out.Err = errors.Join(driver.ErrDeliveryUnknown, out.Err)
		}
		return out
	}
}

// Send attempts exactly one native invocation. An ambiguous write, including
// a transport failure without any delivery evidence, is never replayed.
func (s *Session) Send(ctx context.Context, in driver.Input) (driver.Receipt, error) {
	return s.SendAdmitted(ctx, in, nil)
}

// SendAdmitted signals when the controller has installed its write barrier, or
// rejected admission. A caller racing Stop need not wait for a native ACK.
func (s *Session) SendAdmitted(ctx context.Context, in driver.Input, ready chan<- struct{}) (driver.Receipt, error) {
	signal := func() {
		if ready != nil {
			close(ready)
			ready = nil
		}
	}
	defer signal()
	if in.OperationID == "" {
		return driver.Receipt{State: driver.NotWritten}, errors.New("missing operation ID")
	}
	barrier, ok := s.binding.(driver.WriteBarrier)
	var written chan struct{}
	if ok {
		written = make(chan struct{})
	}
	if _, err := s.begin(ctx, &s.sending, written, nil); err != nil {
		return driver.Receipt{State: driver.NotWritten}, err
	}
	signal()
	defer s.end(&s.sending)
	defer closeOnce(written)
	var r driver.Receipt
	var err error
	if ok {
		r, err = barrier.SendWritten(ctx, in, written)
	} else {
		r, err = s.binding.Send(ctx, in)
	}
	// An opaque native key may be usable inside the binding but impossible
	// to persist. Never turn a permanent format error into receipt-write debt.
	if !driver.ValidReceiptToken(r.TurnID) || s.policy.SpontaneousRuns && r.TurnID != "" {
		if r.State == driver.Accepted {
			return driver.Receipt{State: driver.Unknown, AckID: r.AckID}, errors.Join(driver.ErrDeliveryUnknown, err)
		}
		r.TurnID = ""
	}
	switch r.State {
	case driver.Accepted:
		switch r.Disposition {
		case driver.Handled:
			return r, err
		case driver.Started:
			_, marked := s.binding.(driver.TurnWatermarker)
			if r.TurnID != "" || s.policy.UnkeyedTurns && s.CanConfirmIdle() && (!s.policy.SpontaneousRuns || marked) {
				return r, err
			}
		}
		return driver.Receipt{State: driver.Unknown, AckID: r.AckID}, errors.Join(driver.ErrDeliveryUnknown, err)
	case driver.Rejected, driver.NotWritten:
		if err == nil {
			err = errors.New("input was not accepted")
		}
	default:
		r.State = driver.Unknown
		if !errors.Is(err, driver.ErrDeliveryUnknown) {
			err = errors.Join(driver.ErrDeliveryUnknown, err)
		}
	}
	return r, err
}

// Compact reserves the send slot until the native turn ends, not just until
// its start is acknowledged. A binding with a write barrier remains stoppable.
func (s *Session) Compact(ctx context.Context, instructions string) error {
	c, ok := s.binding.(driver.Compactor)
	var written chan struct{}
	if ok {
		written = make(chan struct{})
	}
	if _, err := s.begin(ctx, &s.sending, written, nil); err != nil {
		return err
	}
	defer s.end(&s.sending)
	defer closeOnce(written)
	if !ok {
		return driver.ErrUnavailable
	}
	return c.CompactWritten(ctx, instructions, written)
}

func closeOnce(ch chan struct{}) {
	if ch == nil {
		return
	}
	select {
	case <-ch:
	default:
		close(ch)
	}
}

// Stop requests interruption. A successful Stop does not release ownership.
func (s *Session) Stop(ctx context.Context) error {
	return s.StopChecked(ctx, nil)
}

// StopTarget identifies the admitted operation even when its first ACK (and
// therefore its native turn ID) is still outstanding.
type StopTarget struct{ Operation, Turn string }

// StopChecked excludes subsequent sends while validating the actor's original
// operation after the admitted send crosses its write barrier.
func (s *Session) StopChecked(ctx context.Context, check func() (StopTarget, error)) error {
	wait, err := s.begin(ctx, &s.stopping, nil, nil)
	if err != nil {
		return err
	}
	defer s.end(&s.stopping)
	if wait != nil {
		select {
		case <-wait:
		case <-s.done:
			return driver.ErrClosed
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if check != nil {
		target, e := check()
		if e != nil {
			return e
		}
		// A checked, anonymous target is a synchronous native action,
		// not a turn that outlives Send. The actor's reservation alone
		// cannot authorize interruption before admission or after return.
		if target == (StopTarget{}) && wait == nil {
			return ErrStaleOperation
		}
		if b, ok := s.binding.(driver.TargetedStopper); ok {
			err := b.StopOperation(ctx, target.Operation, target.Turn)
			if errors.Is(err, driver.ErrBusy) {
				return ErrStaleOperation
			}
			return err
		}
	}
	return s.binding.Stop(ctx)
}

// RecoverPendingInput is called by the owner under its stop fence, after
// StopChecked succeeds and before another submission can be admitted.
func (s *Session) RecoverPendingInput(ctx context.Context, turnSeq uint64, exclude map[string]bool) (string, error) {
	if _, ok := s.binding.(driver.InputRecoverer); !ok {
		return "", nil
	}
	return callCapability(s, func(b driver.InputRecoverer) (string, error) {
		return b.RecoverPendingInput(ctx, turnSeq, exclude)
	})
}

// ClearPendingInput is called by an internal owner under its stop fence after
// StopChecked succeeds. It clears queued input only when every pending item is
// positively identified in allowed and never returns queued text.
func (s *Session) ClearPendingInput(ctx context.Context, turnSeq uint64, allowed map[string]bool) error {
	if _, ok := s.binding.(driver.InputRecoverer); !ok {
		return nil
	}
	return doCapability(s, func(b driver.InputRecoverer) error {
		return b.ClearPendingInput(ctx, turnSeq, allowed)
	})
}

// Close refuses further writes, cancels event forwarding even under
// backpressure, and releases the slot only after native cleanup and all local
// operations are complete. Stream EOF or a terminal turn alone is not proof
// of release. A reaped writer returns its original storage verdict even
// though the caller no longer owes a cleanup retry.
func (s *Session) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if s.released {
		return s.releaseErr
	}
	s.mu.Lock()
	if !s.closing {
		s.closing = true
		close(s.done)
	}
	s.mu.Unlock()
	err := s.binding.Close()
	<-s.pumpDone
	if driver.BindingReleased(err) {
		s.ops.Wait()
		s.owner.release(s)
		s.released, s.releaseErr = true, err
	}
	return err
}
