// Package execution owns one actor's native writer. It does not own durable
// selection, operations or the UI projection. Call blocking methods off-actor;
// post their results with the Session they used, not the current Session.
package execution

import (
	"context"
	"encoding/json"
	"errors"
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
// responsibility. Even a failed Close keeps this writer slot reserved.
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
	s.binding = b
	var in <-chan driver.Event
	if err == nil {
		s.source, in = b.Source(), b.Events()
		key := s.source.Key
		switch {
		case s.source.Epoch != req.Epoch || key.Kind != i.Kind || key.Namespace != ns || key.ID == "",
			req.Resume != nil && key != *req.Resume:
			err = ErrIdentity
		case in == nil:
			err = errors.New("driver binding has no event stream")
		default:
			err = ctx.Err()
		}
	}
	if err != nil {
		close(s.events)
		close(s.pumpDone)
		if closeErr := s.Close(); closeErr != nil {
			return s, errors.Join(err, closeErr)
		}
		return nil, err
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

	closeMu                  sync.Mutex // serialize cleanup attempts, allowing retry on failure
	mu                       sync.Mutex
	closing, released, ended bool
	sending, stopping        bool
	writeDone                chan struct{} // admitted Send's write barrier; nil if unsupported
	activeReq                *activeRequest
	reqOp                    string
	reqOut                   driver.RequestOutcome
	reqDone                  bool
	ops                      sync.WaitGroup
}

type activeRequest struct {
	op      string
	started chan struct{} // closed once StartRequest returns (setting subDone or failing)
	subDone <-chan driver.RequestOutcome
	wrapped chan driver.RequestOutcome
	settled chan struct{}
	once    sync.Once
}

func (r *activeRequest) deliver(s *Session, out driver.RequestOutcome) {
	r.once.Do(func() {
		res := normalizeRequestOutcome(out)
		// Release s.sending BEFORE signalling wrapped so callers waking up
		// from <-sub.Done can immediately admit the next queued request.
		s.mu.Lock()
		s.sending = false
		s.writeDone = nil
		s.reqOp = r.op
		s.reqOut = res
		s.reqDone = true
		if s.activeReq == r {
			s.activeReq = nil
		}
		s.mu.Unlock()
		r.wrapped <- res
		close(r.wrapped)
		close(r.settled)
	})
}

// flushReadyRequest delivers an already-available RequestRunner outcome before
// BindingExited or stream EOF reaches the daemon, without blocking when the
// adapter crashed without ever resolving subDone.
func (s *Session) flushReadyRequest() {
	s.mu.Lock()
	req := s.activeReq
	s.mu.Unlock()
	if req == nil {
		return
	}
	select {
	case <-req.started:
	case <-s.done:
		return
	}
	if req.subDone == nil {
		return
	}
	select {
	case out, ok := <-req.subDone:
		if ok {
			req.deliver(s, out)
			return
		}
		select {
		case <-req.settled:
		case <-s.done:
		}
	default:
	}
}

// RequestOutcome reports an already-settled terminal RequestRunner outcome for
// op without blocking, allowing EOF handling to preserve a delivered verdict.
func (s *Session) RequestOutcome(op string) (driver.RequestOutcome, bool) {
	if op == "" {
		return driver.RequestOutcome{}, false
	}
	s.flushReadyRequest()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reqDone && s.reqOp == op {
		return s.reqOut, true
	}
	return driver.RequestOutcome{}, false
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

// CheckNext is a read-only preflight before a next operation may leave
// the queue. A busy result is retryable only before settings or dispatch.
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

func (s *Session) CanReadPluginSnapshot() bool {
	_, ok := s.binding.(driver.PluginSnapshotReader)
	return ok
}

// PluginSnapshot reads only this generation's already-owned binding.
func (s *Session) PluginSnapshot(ctx context.Context, pluginID string) (json.RawMessage, error) {
	return callCapability(s, func(r driver.PluginSnapshotReader) (json.RawMessage, error) { return r.PluginSnapshot(ctx, pluginID) })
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

// ExecutionPolicy returns a copy of this generation's declaration.
func (s *Session) ExecutionPolicy() driver.ExecutionPolicy { return s.policy }

func (s *Session) Source() driver.Source       { return s.source }
func (s *Session) Events() <-chan driver.Event { return s.events }

func (s *Session) markEnded() {
	s.mu.Lock()
	s.ended = true
	s.mu.Unlock()
}

func (s *Session) forward(in <-chan driver.Event) {
	defer close(s.pumpDone)
	defer close(s.events)
	defer s.markEnded()
	var last uint64
	for {
		select {
		case <-s.done:
			return
		case e, ok := <-in:
			if !ok {
				s.flushReadyRequest()
				return
			}
			if e.Source != s.source || e.Seq <= last {
				continue
			}
			last = e.Seq
			if e.Kind == driver.BindingExited {
				s.flushReadyRequest()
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
func (s *Session) begin(ctx context.Context, active *bool, written chan struct{}) (<-chan struct{}, error) {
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
		if s.sending {
			return nil, driver.ErrBusy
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

// StartRequestAdmitted initiates a request-terminal prompt while holding the
// controller's send slot until the terminal RequestOutcome arrives or Close
// terminates the binding. ready closes as soon as the write barrier is
// installed or admission is rejected.
func (s *Session) StartRequestAdmitted(ctx context.Context, in driver.Input, ready chan<- struct{}) (driver.RequestSubmission, error) {
	signal := func() {
		if ready != nil {
			close(ready)
			ready = nil
		}
	}
	defer signal()
	if in.OperationID == "" {
		return driver.RequestSubmission{State: driver.RequestNotWritten}, errors.New("missing operation ID")
	}
	runner, ok := s.binding.(driver.RequestRunner)
	if !ok {
		return driver.RequestSubmission{State: driver.RequestNotWritten}, driver.ErrUnavailable
	}
	written := make(chan struct{})
	if _, err := s.begin(ctx, &s.sending, written); err != nil {
		return driver.RequestSubmission{State: driver.RequestNotWritten}, err
	}
	req := &activeRequest{
		op:      in.OperationID,
		started: make(chan struct{}),
		wrapped: make(chan driver.RequestOutcome, 1),
		settled: make(chan struct{}),
	}
	s.mu.Lock()
	s.activeReq = req
	s.reqOp = ""
	s.reqDone = false
	s.mu.Unlock()
	signal()
	sub, err := runner.StartRequest(ctx, in, written)
	if err == nil && sub.State == driver.RequestPending && sub.Done != nil {
		// Ensure StopChecked can never deadlock even if an adapter returns
		// RequestPending without closing written.
		select {
		case <-written:
		default:
			close(written)
		}
		req.subDone = sub.Done
		close(req.started)
		go func() {
			defer s.ops.Done()
			var res driver.RequestOutcome
			select {
			case out, ok := <-req.subDone:
				if !ok {
					res = driver.RequestOutcome{State: driver.Unknown, Err: driver.ErrDeliveryUnknown}
				} else {
					res = out
				}
			case <-s.done:
				select {
				case out, ok := <-req.subDone:
					if ok {
						res = out
					} else {
						res = driver.RequestOutcome{State: driver.Unknown, Err: errors.Join(driver.ErrDeliveryUnknown, driver.ErrClosed)}
					}
				default:
					res = driver.RequestOutcome{State: driver.Unknown, Err: errors.Join(driver.ErrDeliveryUnknown, driver.ErrClosed)}
				}
			}
			req.deliver(s, res)
		}()
		return driver.RequestSubmission{State: driver.RequestPending, Done: req.wrapped}, nil
	}
	var resState driver.Delivery
	switch sub.State {
	case driver.RequestNotWritten:
		resState = driver.NotWritten
	case driver.RequestRejected:
		resState = driver.Rejected
	default:
		resState = driver.Unknown
	}
	s.mu.Lock()
	if s.activeReq == req {
		s.reqOp = req.op
		s.reqOut = normalizeRequestOutcome(driver.RequestOutcome{State: resState, Err: err})
		s.reqDone = true
		s.activeReq = nil
	}
	s.mu.Unlock()
	close(req.started)
	close(req.settled)
	s.end(&s.sending)
	switch sub.State {
	case driver.RequestNotWritten, driver.RequestRejected:
		if err == nil {
			err = errors.New("input was not accepted")
		}
		return driver.RequestSubmission{State: sub.State}, err
	default:
		if !errors.Is(err, driver.ErrDeliveryUnknown) {
			err = errors.Join(driver.ErrDeliveryUnknown, err)
		}
		return driver.RequestSubmission{State: driver.RequestUnknown}, err
	}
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
	if _, err := s.begin(ctx, &s.sending, written); err != nil {
		return driver.Receipt{State: driver.NotWritten}, err
	}
	signal()
	defer s.end(&s.sending)
	var r driver.Receipt
	var err error
	if ok {
		r, err = barrier.SendWritten(ctx, in, written)
	} else {
		r, err = s.binding.Send(ctx, in)
	}
	switch r.State {
	case driver.Accepted:
		switch r.Disposition {
		case driver.Handled:
			return r, err
		case driver.Started:
			if r.TurnID != "" || s.policy.UnkeyedTurns && s.CanConfirmIdle() {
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
	if _, err := s.begin(ctx, &s.sending, written); err != nil {
		return err
	}
	defer s.end(&s.sending)
	if !ok {
		return driver.ErrUnavailable
	}
	return c.CompactWritten(ctx, instructions, written)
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
	wait, err := s.begin(ctx, &s.stopping, nil)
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

// Close refuses further writes, cancels event forwarding even under
// backpressure, and releases the slot only after native cleanup and all local
// operations are complete. Stream EOF or a terminal turn alone is not proof
// of release. The caller decides when it is safe to close a busy writer.
func (s *Session) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	s.mu.Lock()
	if s.released {
		s.mu.Unlock()
		return nil
	}
	if !s.closing {
		s.closing = true
		close(s.done)
	}
	s.mu.Unlock()
	err := s.binding.Close()
	<-s.pumpDone
	if err != nil {
		return err
	}
	s.ops.Wait()
	s.mu.Lock()
	s.released = true
	s.mu.Unlock()
	s.owner.release(s)
	return nil
}
