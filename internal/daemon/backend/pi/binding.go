package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/backend/questionnaire"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/view"
)

type binding struct {
	c       *rpc.Client
	d       *Driver
	cwd     string
	guard   *identityGuard
	src     driver.Source
	verify  func(context.Context) error
	sending sync.Mutex
	events  chan driver.Event
	turnSeq atomic.Uint64
	started atomic.Uint64 // latest TurnStarted, even if already settled
	done    chan struct{}
	joined  chan struct{}
	once    sync.Once
	history func(context.Context, string) (driver.History, error)
	dialogs dialogSet
	ended   chan driver.Event

	questions     questionnaire.Inbox
	releaseMCP    func()
	delegateTools []string

	initial      *driver.StateUpdate
	initialLeaf  string
	settings     chan *driver.StateUpdate
	activity     chan readActivity
	refreshStats bool
	reserved     bool
	draft        bool
}

func newBinding(c *rpc.Client, src driver.Source, verify func(context.Context) error) *binding {
	b := &binding{c: c, src: src, verify: verify, events: make(chan driver.Event, 16), done: make(chan struct{}), joined: make(chan struct{}), ended: make(chan driver.Event, 16)}
	b.settings = make(chan *driver.StateUpdate)
	b.activity = make(chan readActivity)
	return b
}
func (b *binding) DelegationTools() []string   { return b.delegateTools }
func (b *binding) TurnWatermark() uint64       { return b.turnSeq.Load() }
func (b *binding) Source() driver.Source       { return b.src }
func (b *binding) Events() <-chan driver.Event { return b.events }
func (b *binding) check(ctx context.Context) error {
	select {
	case <-b.done:
		return driver.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

// RPC failures can carry subprocess stderr or native rejection text. Neither
// is suitable for a receipt or a UI error. Preserve only local classifications.
func safeBindingError(e error) error {
	if e == nil {
		return nil
	}
	for _, safe := range []error{driver.ErrSettingsUnconfirmed, driver.ErrHistory, driver.ErrBusy, driver.ErrClosed, driver.ErrNotFound, context.DeadlineExceeded, context.Canceled} {
		if errors.Is(e, safe) {
			return safe
		}
	}
	return driver.ErrUnavailable
}
func (b *binding) acquireWrite(ctx context.Context, written chan<- struct{}) (func(), error) {
	locked := false
	release := sync.OnceFunc(func() {
		if locked {
			b.sending.Unlock()
		}
		if written != nil {
			close(written)
		}
	})
	if err := b.check(ctx); err != nil {
		release()
		return nil, err
	}
	if locked = b.sending.TryLock(); !locked {
		release()
		return nil, driver.ErrBusy
	}
	return release, nil
}
func (b *binding) Send(ctx context.Context, input driver.Input) (driver.Receipt, error) {
	return b.SendWritten(ctx, input, nil)
}
func (b *binding) SendWritten(ctx context.Context, input driver.Input, written chan<- struct{}) (driver.Receipt, error) {
	notWritten := driver.Receipt{State: driver.NotWritten}
	// Release admission at the write boundary, even on a preflight failure.
	release, err := b.acquireWrite(ctx, written)
	if err != nil {
		return notWritten, err
	}
	defer release()
	if input.OperationID == "" || strings.TrimSpace(input.Text) == "" && len(input.Images) == 0 {
		return notWritten, errors.New("Pi input requires operation ID and content")
	}
	steer := input.Intent == "steer"
	if input.Intent != "" && input.Intent != "next" && !steer {
		return notWritten, errors.New("unsupported input intent")
	}
	if input.Speed != "" || b.guard == nil {
		return notWritten, driver.ErrUnavailable
	}
	if input.Provider != "" || input.Model != "" || input.Thinking != "" || len(input.Images) > 0 || input.Intent != "" {
		if err := b.check(ctx); err != nil {
			return notWritten, err
		}
		if err := b.verify(ctx); err != nil {
			return notWritten, safeBindingError(err)
		}
		if b.d == nil {
			return notWritten, driver.ErrUnavailable
		}
		if err := b.prepareRoute(ctx, input); err != nil {
			return notWritten, safeBindingError(err)
		}
	} else {
		if err := b.checkIdle(ctx); err != nil {
			return notWritten, err
		}
	}
	images := make([]view.Image, len(input.Images))
	for i, im := range input.Images {
		images[i] = view.Image{Data: im.Data, MimeType: im.MIMEType}
	}
	b.dialogs.Lock()
	if steer {
		if b.dialogs.interrupted || len(b.dialogs.pending) != 0 || len(b.dialogs.ambiguous) != 0 {
			b.dialogs.Unlock()
			return notWritten, driver.ErrBusy
		}
	} else {
		// Only a fresh idle prompt can clear an abort without agent_settled.
		b.dialogs.interrupted = false
	}
	b.dialogs.Unlock()
	cmd := rpcPrompt(input.Text, images, steer)
	cmd.operation = input.OperationID
	// No operation ID is sent as a pretend Pi message ID. Only the correlated
	// response to this one native prompt is evidence; timeout/EOF are ambiguous.
	// Serialize settings through the actual prompt write, not through its
	// (possibly turn-long) ACK: interruption remains possible.
	data, id, err := cmd.WriteNotified(ctx, b.c, release)
	if err != nil {
		if _, ok := errors.AsType[*rpc.ResponseError](err); ok {
			return driver.Receipt{State: driver.Rejected}, errors.New("Pi rejected prompt")
		}
		if errors.Is(err, rpc.ErrMalformedReply) || errors.Is(err, rpc.ErrInvalidFrame) || errors.Is(err, rpc.ErrFrameTooLarge) {
			return driver.Receipt{State: driver.Unknown, AckID: id}, driver.ErrDeliveryUnknown
		}
		return driver.Receipt{State: driver.Unknown}, errors.Join(driver.ErrDeliveryUnknown, ctx.Err())
	}
	r := rpcPromptReceipt(data, id, steer)
	if r.State != driver.Accepted {
		return r, driver.ErrDeliveryUnknown
	}
	return r, nil
}

func (b *binding) Stop(ctx context.Context) error {
	if err := b.check(ctx); err != nil {
		return err
	}
	if err := b.verify(ctx); err != nil {
		return safeBindingError(err)
	}
	if b.questions != nil {
		if err := b.questions.Send(ctx, questionnaire.Command{}, b.done, b.joined); err != nil {
			return err
		}
	}
	// Revoke pending occurrences before asking Pi to interrupt; an unclear
	// abort ACK cannot restore an old grant.
	s := &b.dialogs
	s.Lock()
	s.interrupted = true
	ends := s.revokeLocked()
	aborted := maps.Clone(s.ambiguous)
	s.Unlock()
	for _, end := range ends {
		b.endedDialog(end)
	}
	if _, err := rpcAbort().Write(ctx, b.c); err != nil {
		if classified := actionWriteError(err); classified != driver.ErrDeliveryUnknown {
			return classified
		}
		return errors.Join(driver.ErrDeliveryUnknown, ctx.Err())
	}
	s.Lock()
	for nativeID, id := range aborted {
		if s.ambiguous[nativeID] == id {
			delete(s.ambiguous, nativeID)
		}
	}
	s.Unlock()
	return nil
}

// RecoverPendingInput runs only after an acknowledged abort. Pi may have
// settled the run without draining its steering and follow-up queues.
func (b *binding) RecoverPendingInput(ctx context.Context, turnSeq uint64, exclude map[string]bool) (string, error) {
	_, sample, pending, err := b.waitPendingInput(ctx, turnSeq)
	if err != nil || !pending {
		return "", err
	}
	raw, err := b.clearPendingQueue(ctx, turnSeq, sample.received)
	if err != nil {
		return "", err
	}
	return clearedDraft(raw, sample.steering, exclude)
}

// ClearPendingInput runs after an acknowledged internal abort. It clears Pi's
// pending queue only when every pending item is positively identified in
// allowed and no follow-up or unattributed entries exist, never returning text.
func (b *binding) ClearPendingInput(ctx context.Context, turnSeq uint64, allowed map[string]bool) error {
	activity, sample, pending, err := b.waitPendingInput(ctx, turnSeq)
	if err != nil || !pending {
		return err
	}
	if !canClearPending(activity, sample, allowed) {
		return driver.ErrBusy
	}
	raw, err := b.clearPendingQueue(ctx, turnSeq, sample.received)
	if err != nil {
		return err
	}
	_, err = clearedDraft(raw, nil, nil)
	return err
}

func canClearPending(activity session.NativeActivity, sample readActivity, allowed map[string]bool) bool {
	if len(allowed) == 0 || len(sample.steering) == 0 || sample.followUp != 0 {
		return false
	}
	if !activity.MatchesSteeringOnly(len(sample.steering)) {
		return false
	}
	for _, op := range sample.steering {
		if op == "" || !allowed[op] {
			return false
		}
	}
	return true
}

func (b *binding) waitPendingInput(ctx context.Context, turnSeq uint64) (activity session.NativeActivity, sample readActivity, pending bool, err error) {
	// The ACK can precede native quiescence. Wait under the stop deadline
	// only when there is input to recover. Never retry a queue mutation.
	for delay := 50 * time.Millisecond; ; delay = min(2*delay, 500*time.Millisecond) {
		before, beforeErr := b.activityStamp(ctx)
		if beforeErr != nil && !errors.Is(beforeErr, driver.ErrBusy) {
			return activity, sample, false, beforeErr
		}
		raw, err := b.guard.state(ctx)
		if err != nil {
			return activity, sample, false, err
		}
		activity = session.NativeActivity{}
		if json.Unmarshal(raw, &activity) != nil || !activity.Valid() {
			return activity, sample, false, driver.ErrUnavailable
		}
		if !activity.HasPending() {
			return activity, sample, false, nil
		}
		// Drain events through the state reply. A spontaneous run may have
		// both started and settled while the abort was in flight.
		sample, err = b.readActivity(ctx, false)
		if err != nil && !errors.Is(err, driver.ErrBusy) {
			return activity, sample, false, err
		}
		if b.started.Load() > turnSeq {
			return activity, sample, false, driver.ErrBusy
		}
		if beforeErr == nil && err == nil && before == sample.serial && activity.Stopped() {
			return activity, sample, true, nil
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return activity, sample, false, ctx.Err()
		}
	}
}

func (b *binding) clearPendingQueue(ctx context.Context, turnSeq, through uint64) (json.RawMessage, error) {
	if err := b.actionOwner(ctx); err != nil {
		return nil, err
	}
	if b.started.Load() > turnSeq || b.c.EnqueuedEvents() != through {
		return nil, driver.ErrBusy
	}
	raw, err := rpcClearQueue().Write(ctx, b.c)
	if err != nil {
		return nil, actionWriteError(err)
	}
	// Pi has already removed the text. Reject a retired or known-drifted
	// writer, but don't make the outcome depend on another RPC or its deadline.
	if err := b.actionOwner(context.WithoutCancel(ctx)); err != nil {
		return nil, errors.Join(driver.ErrDeliveryUnknown, err)
	}
	return raw, nil
}

func (b *binding) Close() error {
	b.once.Do(func() {
		if b.releaseMCP != nil {
			b.releaseMCP()
		}
		b.c.StopWrites()
		close(b.done)
	})
	err := safeBindingError(b.c.Close())
	<-b.joined
	if b.d == nil {
		return err
	}
	// Fence the authenticated identity before relinquishing the active
	// writer. Neither a late write nor a replacement path can clear it.
	if err != nil || b.draft && b.guard.drift.Load() {
		b.d.fenceDraft(b.src.Key)
	}
	if err != nil && !b.c.Reaped() {
		return err
	}
	// Report the failed shutdown on release. A retry for this generation
	// has no resources left to free; it cannot remove the storage fence
	// or the active entry of a replacement.
	if b.d.active.CompareAndDelete(b.src.Key, b) && err != nil {
		return driver.ErrUnconfirmedExit
	}
	return nil
}
func (b *binding) pump(initial []stagedEvent, events *runEvents) {
	events.pumping = true
	defer close(b.joined)
	defer close(b.events)
	defer b.dialogs.clear()
	probes := make(chan leafProbe, 1)
	var seq, compaction uint64
	emit := func(e driver.Event) bool {
		seq++
		e.Source = b.src
		e.Seq = seq
		if e.Kind == driver.TurnStarted {
			b.started.Store(seq)
		}
		if e.Kind == driver.TurnStarted || e.Kind == driver.TurnEnded {
			// Publish before the pump can offer its next activity sample,
			// even when neither event queue has drained to the actor.
			b.turnSeq.Store(seq)
		}
		select {
		case b.events <- e:
			return true
		case <-b.done:
			return false
		}
	}
	if !emit(driver.Event{Kind: driver.IdentityReady, Text: events.initialName}) {
		return
	}
	// A question can be active even when its context has no Done channel.
	questionOpen := false
	questions := questionnaire.Pump{Emit: func(e driver.Event) bool {
		questionOpen = e.Kind == driver.ApprovalRequested
		return emit(e)
	}}
	defer questions.Close()
	publish := func(e driver.Event, received time.Time, settled bool) bool {
		if e.Kind == driver.ApprovalRequested {
			var ok bool
			if e, ok = b.track(e, received, settled); !ok {
				return true
			}
		}
		if e.Kind == driver.BindingError {
			return questions.Withdraw() && emit(e)
		}
		if e.Kind == driver.TurnEnded {
			if !questions.Withdraw() {
				return false
			}
			for _, end := range b.dialogs.clear() {
				if !emit(end) {
					return false
				}
			}
		} else if e.Kind == driver.StateUpdated && e.State != nil && e.State.Compacting != nil {
			compaction++
		} else {
			return emit(e)
		}
		if !emit(e) {
			return false
		}
		// Coalesce pending reads, including staged events. Standalone
		// compaction ends need a fresh proof; active runs wait for settlement.
		select {
		case <-probes:
		default:
		}
		if !events.active && !events.compacting && !events.orphanPending {
			probes <- leafProbe{turn: events.displayTurn(), compaction: compaction}
		}
		return true
	}
	// A slow consumer can stall replay between a request and its already
	// buffered withdrawal. Preserve the event order without granting a reply.
	settledThrough := len(initial)
	for settledThrough > 0 && initial[settledThrough-1].event.Kind != driver.TurnEnded {
		settledThrough--
	}
	for i, e := range initial {
		if !publish(e.event, e.received, i < settledThrough) {
			return
		}
	}
	// Coalesce staged settlements before starting the single reader. Keep
	// draining live RPC frames while the selected-leaf readback is pending.
	ctx, cancel := context.WithCancel(context.Background())
	proven := make(chan leafProbe, 1)
	joined := make(chan struct{})
	go func() { defer close(joined); b.proveLeaves(ctx, probes, proven) }()
	var stats view.Stats
	if b.initial != nil && b.initial.Stats != nil {
		stats = *b.initial.Stats
	}
	var reading *stateRead
	var refreshed chan stateResult
	var retryIdle <-chan time.Time
	var retryDelay time.Duration
	defer func() {
		cancel()
		<-joined
		if refreshed != nil {
			<-refreshed
		}
	}()
	for {
		// A verification RPC reply can overtake queued lifecycle events.
		// Drain through admission before accepting even a final confirmation.
		if cmd := questions.TakeReady(events.received); cmd != nil {
			if cmd.StartCancelled() {
				cmd.Reject()
			} else if !questions.Handle(*cmd, events.displayTurn()) {
				return
			}
		}
		inbox := questions.Inbox(b.questions)
		orphan := events.orphanPending && !events.active
		if !orphan {
			retryIdle, retryDelay = nil, 0
		}
		if refreshed == nil && events.request != nil && (b.refreshStats || orphan) {
			retryIdle = nil
			reading = events.request
			reading.orphanCompaction = orphan
			reading.window, reading.full = events.window, events.needFull
			refreshed = make(chan stateResult, 1)
			go func() { refreshed <- b.refreshState(ctx, reading, stats) }()
		}
		activity := b.activity
		if events.received < b.c.EnqueuedEvents() {
			activity = nil // a prior RPC reply may have overtaken the event queue
		}
		select {
		case <-b.done:
			return
		case activity <- readActivity{
			serial: events.activity, received: events.received, busy: events.active || events.compacting,
			steerBlocked: events.compacting || questionOpen,
			steering:     slices.Clone(events.live.steers.slots),
			followUp:     events.live.steers.followUp,
		}:
		case settings := <-b.settings:
			events.window = settings.Model.ContextWindow
			if !emit(driver.Event{Kind: driver.StateUpdated, State: settings}) {
				return
			}
		case <-retryIdle:
			retryIdle = nil
			if events.request == nil {
				events.request = &stateRead{idleOnly: true}
			}
		case result := <-refreshed:
			refreshed = nil
			if reading != events.request {
				continue
			}
			events.request, events.needFull = nil, false
			if orphan && b.actionOwner(ctx) == nil && b.c.Err() == nil {
				// A reply can overtake the event queue. A lost proof or a
				// timeout needs another read, not another stats refresh.
				obs := result.idle
				if obs.idle && !questionOpen && obs.through == events.received && obs.through == b.c.EnqueuedEvents() {
					events.orphanPending = false
					end := driver.Event{Kind: driver.StateUpdated, State: &driver.StateUpdate{Compacting: new(false)}}
					if !publish(end, time.Time{}, false) {
						return
					}
				} else if !obs.nativeBusy {
					// An explicit native busy report waits for the next edge.
					retryDelay = min(max(50*time.Millisecond, 2*retryDelay), 5*time.Second)
					retryIdle = time.After(retryDelay)
				}
			}
			update := result.update
			if update.Stats != nil {
				stats = *update.Stats
				if !emit(driver.Event{Kind: driver.StateUpdated, State: &update}) {
					return
				}
			}
		case proof := <-proven:
			if events.active || events.compacting || proof.compaction != compaction || proof.turn != events.displayTurn() {
				continue
			}
			if !emit(driver.Event{Kind: driver.HistoryStable, TurnID: proof.turn, ItemID: proof.through}) {
				return
			}
		case <-questions.Cancelled():
			if !questions.Withdraw() {
				return
			}
		case cmd := <-inbox:
			questions.Stage(cmd, b.c.EnqueuedEvents())
		case ended := <-b.ended:
			if !emit(ended) {
				return
			}
		case raw, ok := <-b.c.Events():
			if !ok {
				if !questions.Withdraw() || b.c.Err() != nil && !emit(driver.Event{Kind: driver.BindingError, Text: "Pi transport ended"}) {
					return
				}
				emit(driver.Event{Kind: driver.BindingExited})
				return
			}
			e, ok, err := events.translateFrame(raw)
			if err != nil {
				b.dialogs.Lock()
				b.dialogs.revokeLocked()
				b.dialogs.Unlock()
				if !questions.Withdraw() || !emit(driver.Event{Kind: driver.BindingError, Text: "Pi RPC stream error"}) {
					return
				}
				continue
			}
			if ok && !publish(e, time.Now(), false) {
				return
			}
		}
	}
}

// Pi reports a failed/aborted assistant separately from its run boundary.
// Preserve that outcome through agent_end/agent_settled without forwarding
// the optional native error text. A retry or a new run resets it.
type runEvents struct {
	failed, active bool
	afterPrompt    string // write marker at the first start of this unsettled run
	compacting     bool
	orphanPending  bool // standalone compaction still awaiting positive idle evidence
	outcome        driver.TurnOutcome
	run, item      uint64
	activity       uint64
	received       uint64
	live           liveRun
	pumping        bool
	stagedBytes    int
	initialName    string
	window         int
	request        *stateRead
	needFull       bool
}

func (r *runEvents) displayTurn() string { return fmt.Sprintf("pi:display:%d", r.run) }
func (r *runEvents) displayItem() string { return fmt.Sprintf("%s:%d", r.displayTurn(), r.item) }

// A skipped frame is not evidence of a turn boundary or a dead binding.
func (run *runEvents) translateFrame(raw rpc.Event) (driver.Event, bool, error) {
	run.received++
	if raw.Err != nil {
		run.live.steers = steerSlots{}
	}
	if raw.QueuedOperation != "" && run.live.steers.added {
		slots := run.live.steers.slots
		slots[len(slots)-1] = raw.QueuedOperation
		run.live.steers.added = false
	}
	if diagnostic := raw.FrameDiagnostic(); diagnostic != "" {
		return driver.Event{Kind: driver.TurnDiagnostic, Text: diagnostic, State: &driver.StateUpdate{Panel: &driver.PanelUpdate{
			Kind: "notice", Level: "warning", Text: diagnostic + "; skipped a frame, displayed history may be incomplete",
		}}}, true, nil
	}
	if raw.Err != nil {
		return driver.Event{}, false, raw.Err
	}
	active := run.active
	e, ok := run.translate(raw.Data)
	if e.Kind == driver.TurnStarted {
		// A retry starts another display turn, not another run. A prompt
		// written since the first agent_start cannot own this retry.
		if !active {
			if raw.AfterPrompt != run.afterPrompt {
				run.live.steers.primary = raw.AfterPrompt
			}
			run.afterPrompt = raw.AfterPrompt
		}
		e.AfterPrompt = run.afterPrompt
	}
	if ok && !run.pumping {
		// Budget input and legacy text across both startup reads. Include cumulative
		// frames too: even tiny deltas can retain many projected rows.
		run.stagedBytes += len(raw.Data) + len(e.Text)
		if e.Live != nil {
			body, err := json.Marshal(e.Live)
			if err != nil {
				return driver.Event{}, false, errors.New("invalid Pi startup display")
			}
			run.stagedBytes += len(body)
		}
		if run.stagedBytes > 1<<20 {
			return driver.Event{}, false, errors.New("Pi startup event buffer exhausted")
		}
	}
	return e, ok, nil
}

func (run *runEvents) translate(data json.RawMessage) (driver.Event, bool) {
	slots := &run.live.steers
	next := slots.next
	slots.next = ""
	var envelope struct {
		Type, TurnID, ItemID string
		Name, Level          *string
	}
	if json.Unmarshal(data, &envelope) != nil {
		if e, valid := DecodeEvent(data); valid && !e.UI {
			run.activity++
		}
		return run.invalidRecord(data)
	}
	// A native event can overtake a snapshot even if it has no projection.
	if envelope.Type != "extension_ui_request" {
		run.activity++
	}
	switch envelope.Type {
	case "queue_update":
		slots.primary = ""
		if run.active {
			slots.update(data)
		} else {
			*slots = steerSlots{}
		}
		return driver.Event{}, false
	case "session_info_changed", "thinking_level_changed":
		if len(data) > maxLiveBytes {
			return driver.Event{}, false
		}
	case "extension_ui_request":
		ui := rpcDecodeUI(data, time.Now())
		var panel driver.PanelUpdate
		switch {
		case ui.Dialog != nil:
			return dialogRequest(ui.Dialog, run.displayTurn()), true
		case ui.Status != nil:
			panel = driver.PanelUpdate{Kind: "status", Key: ui.Status.Key, Text: ui.Status.Text}
		case ui.Widget != nil:
			panel = driver.PanelUpdate{Kind: "widget", Key: ui.Widget.Key, Lines: ui.Widget.Lines, Placement: ui.Widget.Placement}
		case ui.Notice != nil:
			panel = driver.PanelUpdate{Kind: "notice", Text: ui.Notice.Message, Level: ui.Notice.Level}
		case ui.Editor != nil:
			panel = driver.PanelUpdate{Kind: "editor", Text: ui.Editor.Text}
		default:
			return driver.Event{}, false
		}
		return driver.Event{Kind: driver.StateUpdated, State: &driver.StateUpdate{Panel: &panel}}, true
	}
	native, record, ok := DecodeActorEvent(data)
	if !ok {
		return run.invalidRecord(data)
	}
	if native.InvalidateStats {
		run.request = nil
	}
	if native.RunStarted {
		run.needFull = false
	}
	if native.Settled {
		run.needFull = true
	}
	if native.RequestStats || native.Settled {
		run.request = &stateRead{}
	}
	e := driver.Event{TurnID: envelope.TurnID, ItemID: envelope.ItemID, State: &driver.StateUpdate{}}
	switch envelope.Type {
	// Several model turns can belong to one unkeyed run. Display IDs must
	// never replace the native correlation on the two lifecycle edges.
	case "agent_start":
		run.failed, run.active = false, true
		run.outcome = driver.NoTurnEvidence
		run.run++
		run.item = 1
		// Retries start a new display turn. WorkingState resets itself only
		// after settlement and keeps its extension factory across runs.
		run.live = liveRun{working: run.live.working}
		e.Kind = driver.TurnStarted
	case "auto_retry_start":
		run.live.steers = steerSlots{}
		run.failed, run.outcome = false, driver.NoTurnEvidence
		return driver.Event{}, false
	// agent_end may precede retries. Only settlement closes
	// the run, and the actor still verifies idle separately.
	case "agent_settled":
		e.Kind, e.Outcome = driver.TurnEnded, run.outcome
		if native.RunFailed {
			e.Outcome = driver.TurnInterrupted
		}
		// An unpaired settlement still withdraws requests and advances the
		// turn watermark, but cannot end standalone compaction by itself.
		if !run.active && run.compacting {
			run.orphanPending = true
		}
		if !run.orphanPending {
			e.State.Compacting = new(false)
		}
		run.active, run.compacting = false, false
		if run.failed || native.RunFailed {
			e.State.Failed = true
		}
	case "compaction_start", "compaction_end":
		e.Kind = driver.StateUpdated
		run.compacting = envelope.Type == "compaction_start"
		run.orphanPending = false
		e.State.Compacting = new(run.compacting)
	case "session_info_changed":
		if envelope.Name == nil {
			return driver.Event{}, false
		}
		e.Kind, e.Text = driver.NameUpdated, driver.DisplayTitle(*envelope.Name, "").Name
	case "thinking_level_changed":
		if envelope.Level == nil {
			return driver.Event{}, false
		}
		e.Kind, e.State.Thinking = driver.StateUpdated, envelope.Level
	case "turn_start":
		if !run.active {
			return driver.Event{}, false
		}
		e.Kind = driver.StateUpdated
	case "message_start", "message_update", "message_end",
		"tool_execution_start", "tool_execution_update", "tool_execution_end":
		if !run.active {
			return driver.Event{}, false
		}
		// Optional display fields can be malformed. A top-level assistant
		// stop reason still decides settlement, independent of projection.
		if native.AssistantEnded && !run.failed {
			run.outcome, run.failed = native.Outcome, native.RunFailed
		}
		// Pi may prefix the prompt with a system message declaring tools or
		// updating instructions. It doesn't consume the first user echo.
		if slots.primary != "" && (envelope.Type == "message_start" || envelope.Type == "message_end") &&
			record.Decoded != nil && record.Decoded.ParentToolCallID == "" {
			var msg struct{ Role, ParentToolCallID string }
			if json.Unmarshal(record.Decoded.Message, &msg) == nil && msg.Role == "system" && msg.ParentToolCallID == "" {
				return driver.Event{}, false
			}
		}
		// A missing primary echo must not transfer its operation to a
		// later anonymous steer. A retry or queue change also ends this grant.
		primary := slots.primary
		slots.primary = ""
		if record.Decoded == nil {
			return driver.Event{}, false
		}
		if strings.HasPrefix(envelope.Type, "tool_execution_") && record.Decoded.ParentToolCallID == "" {
			return run.toolOccurrence(record)
		}
		if primary != "" && (envelope.Type == "message_start" || envelope.Type == "message_end") {
			slots.current = primary
		} else if envelope.Type == "message_start" {
			slots.current = next
		}
		event, ok := run.displayEvent(record)
		if envelope.Type == "message_end" || envelope.Type == "message_start" && event.Kind != driver.UserUpdated {
			slots.current = ""
		}
		if ok && native.ErrorMessage != "" {
			if event.State == nil {
				event.State = &driver.StateUpdate{}
			}
			event.State.Panel = &driver.PanelUpdate{Kind: "notice", Level: "error", Text: native.ErrorMessage}
		}
		return event, ok
	default:
		return driver.Event{}, false
	}
	run.apply(record, &e)
	if e.Kind == driver.TurnEnded {
		// Preserve the completed usage and freeze pending slot IDs for Stop
		// until the queue changes or a new run replaces this display.
		run.live = liveRun{working: run.live.working, steers: steerSlots{slots: slots.slots, followUp: slots.followUp}}
	}
	return e, true
}
