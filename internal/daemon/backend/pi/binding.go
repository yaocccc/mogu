package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

type binding struct {
	c             *rpc.Client
	src           driver.Source
	verify        func(context.Context) error
	prepare       func(context.Context, driver.Input) error
	beforePrefix  func(context.Context, driver.Input) error
	prefixMessage func(context.Context, driver.Input) string
	sending       sync.Mutex
	events        chan driver.Event
	done          chan struct{}
	joined        chan struct{}
	once          sync.Once
	history       func(context.Context, string) (driver.History, error)
	dialogs       dialogSet
	ended         chan driver.Event
}

func newBinding(c *rpc.Client, src driver.Source, verify func(context.Context) error) *binding {
	b := &binding{c: c, src: src, verify: verify, events: make(chan driver.Event, 16), done: make(chan struct{}), joined: make(chan struct{}), ended: make(chan driver.Event, 16)}
	return b
}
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
	for _, safe := range []error{handoff.ErrBudget, handoff.Reason("handoff_model_window_unconfirmed"), driver.ErrHistory, driver.ErrBusy, driver.ErrClosed, driver.ErrNotFound, context.DeadlineExceeded, context.Canceled} {
		if errors.Is(e, safe) {
			return safe
		}
	}
	return driver.ErrUnavailable
}
func (b *binding) Send(ctx context.Context, input driver.Input) (driver.Receipt, error) {
	return b.SendWritten(ctx, input, nil)
}
func (b *binding) SendWritten(ctx context.Context, input driver.Input, written chan<- struct{}) (driver.Receipt, error) {
	// Release admission at the write boundary, even on a preflight failure.
	locked := false
	release := sync.OnceFunc(func() {
		if locked {
			b.sending.Unlock()
		}
		if written != nil {
			close(written)
		}
	})
	defer release()
	notWritten := driver.Receipt{State: driver.NotWritten}
	if err := b.check(ctx); err != nil {
		return notWritten, err
	}
	if locked = b.sending.TryLock(); !locked {
		return notWritten, driver.ErrBusy
	}
	if input.OperationID == "" || strings.TrimSpace(input.Text) == "" && len(input.Images) == 0 {
		return notWritten, errors.New("Pi input requires operation ID and content")
	}
	if err := b.verify(ctx); err != nil {
		return notWritten, safeBindingError(err)
	}
	if err := b.check(ctx); err != nil {
		return notWritten, err
	}
	v := proto.PromptParams{Text: input.Text}
	switch input.Intent {
	case "", proto.BehaviorSteer:
		v.Behavior = proto.BehaviorSteer
	case proto.BehaviorFollowUp:
		v.Behavior = proto.BehaviorFollowUp
	case "next": // A racing native run must reject the prompt.
	default:
		return notWritten, errors.New("unsupported input intent")
	}
	if input.Provider != "" || input.Model != "" || input.Thinking != "" || len(input.Images) > 0 || input.Intent != "" {
		if b.prepare == nil {
			return notWritten, driver.ErrUnavailable
		}
		if err := b.prepare(ctx, input); err != nil {
			return notWritten, safeBindingError(err)
		}
	}
	v.Images = make([]view.Image, len(input.Images))
	for i, im := range input.Images {
		v.Images[i] = view.Image{Data: im.Data, MimeType: im.MIMEType}
	}
	cmd := pirpc.RoutedPrompt(v)
	if input.PrefixStart != nil {
		if b.beforePrefix == nil {
			return notWritten, driver.ErrUnavailable
		}
		if err := b.beforePrefix(ctx, input); err != nil {
			return notWritten, safeBindingError(err)
		}
	}
	// No operation ID is sent as a pretend Pi message ID. Only the correlated
	// response to this one native prompt is evidence; timeout/EOF are ambiguous.
	// Serialize settings through the actual prompt write, not through its
	// (possibly turn-long) ACK: busy steering and interruption remain possible.
	data, id, err := cmd.WriteNotified(ctx, b.c, release)
	if err != nil {
		if _, ok := errors.AsType[*rpc.ResponseError](err); ok {
			return driver.Receipt{State: driver.Rejected}, errors.New("Pi rejected prompt")
		}
		return driver.Receipt{State: driver.Unknown}, errors.Join(driver.ErrDeliveryUnknown, ctx.Err())
	}
	r := driver.Receipt{State: driver.Accepted, AckID: id}
	switch pirpc.Disposition(data) {
	case "handled":
		r.AckID = handledAckPrefix + id
		return r, nil
	case "queued": // Native queue admission, not start or input readback.
		r.AckID = "pi:queued:" + id
		return r, nil
	case "started": // The only receipt for which a prefix input might exist.
	default:
		return driver.Receipt{State: driver.Unknown, AckID: id}, driver.ErrDeliveryUnknown
	}
	if input.PrefixStart != nil {
		r.MessageID = b.prefixMessage(ctx, input)
	}
	return r, nil
}

// The controller preserves Accepted + AckID, but normalizes unfamiliar delivery
// states to Unknown. Tag the correlated ACK (never a native item or turn) until
// the neutral Receipt has a disposition field. Ordinary ACKs are client-generated.
const handledAckPrefix = "pi:handled:"

func PromptHandled(r driver.Receipt) bool {
	return r.State == driver.Accepted && r.MessageID == "" && r.TurnID == "" && strings.HasPrefix(r.AckID, handledAckPrefix) && len(r.AckID) > len(handledAckPrefix)
}

func (b *binding) Stop(ctx context.Context) error {
	if err := b.check(ctx); err != nil {
		return err
	}
	if err := b.verify(ctx); err != nil {
		return safeBindingError(err)
	}
	// Revoke pending occurrences before asking Pi to interrupt; an unclear
	// abort ACK cannot restore an old grant.
	for _, end := range b.dialogs.clear() {
		b.endedDialog(end)
	}
	_, err := pirpc.Abort().Write(ctx, b.c, nil)
	return safeBindingError(err)
}
func (b *binding) Close() error {
	b.once.Do(func() { close(b.done) })
	err := b.c.Close()
	<-b.joined
	return safeBindingError(err)
}
func (b *binding) pump(initial []stagedEvent, events *runEvents) {
	defer close(b.joined)
	defer close(b.events)
	defer b.dialogs.clear()
	probes := make(chan string, 1)
	var seq uint64
	emit := func(e driver.Event) bool {
		seq++
		e.Source = b.src
		e.Seq = seq
		select {
		case b.events <- e:
			return true
		case <-b.done:
			return false
		}
	}
	if !emit(driver.Event{Kind: driver.IdentityReady}) {
		return
	}
	publish := func(e driver.Event, received time.Time, settled bool) bool {
		if e.Kind == driver.ApprovalRequested {
			if d := e.Dialog; d.TimeoutMS > 0 && int64(d.TimeoutMS) <= maxDialogTimeoutMS {
				// Account for time spent in the bounded unauthenticated startup buffer.
				remaining := time.Until(received.Add(time.Duration(d.TimeoutMS) * time.Millisecond)).Milliseconds()
				if remaining <= 0 {
					return true
				}
				d.TimeoutMS = int(remaining)
			}
			if !b.track(e, settled) {
				b.dialogs.clear()
				return emit(driver.Event{Kind: driver.BindingError, Text: "Pi dialog identity unavailable"})
			}
		}
		if e.Kind != driver.TurnEnded {
			return emit(e)
		}
		for _, end := range b.dialogs.clear() {
			if !emit(end) {
				return false
			}
		}
		if !emit(e) {
			return false
		}
		// Startup translation may already have entered a later run. Only
		// the latest settled branch can supply a current selected leaf.
		if !events.active {
			select {
			case <-probes:
			default:
			}
			probes <- events.displayTurn()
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
	proven := make(chan driver.Event, 1)
	joined := make(chan struct{})
	go func() { defer close(joined); b.proveLeaves(ctx, probes, proven) }()
	defer func() { cancel(); <-joined }()
	for {
		select {
		case <-b.done:
			return
		case ev := <-proven:
			if !events.active && ev.TurnID == events.displayTurn() && !emit(ev) {
				return
			}
		case ended := <-b.ended:
			if !emit(ended) {
				return
			}
		case raw, ok := <-b.c.Events():
			if !ok {
				if b.c.Err() != nil && !emit(driver.Event{Kind: driver.BindingError, Text: "Pi transport ended"}) {
					return
				}
				emit(driver.Event{Kind: driver.BindingExited})
				return
			}
			e, ok, err := events.translateFrame(raw)
			if err != nil {
				b.dialogs.clear()
				if !emit(driver.Event{Kind: driver.BindingError, Text: "Pi RPC stream error"}) {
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
	outcome        driver.TurnOutcome
	run, item      uint64
	text           strings.Builder
}

func (r *runEvents) displayTurn() string { return fmt.Sprintf("pi:display:%d", r.run) }
func (r *runEvents) displayItem() string { return fmt.Sprintf("%s:%d", r.displayTurn(), r.item) }

// A skipped frame is not evidence of a turn boundary or a dead binding.
func (run *runEvents) translateFrame(raw rpc.Event) (driver.Event, bool, error) {
	if diagnostic := raw.FrameDiagnostic(); diagnostic != "" {
		return driver.Event{Kind: driver.TurnDiagnostic, Text: diagnostic}, true, nil
	}
	if raw.Err != nil {
		return driver.Event{}, false, raw.Err
	}
	e, ok := run.translate(raw.Data)
	return e, ok, nil
}

func (run *runEvents) translate(data json.RawMessage) (driver.Event, bool) {
	var envelope struct{ Type string }
	if json.Unmarshal(data, &envelope) == nil && envelope.Type == "extension_ui_request" {
		d := pirpc.DecodeUI(data, time.Now()).Dialog
		if d == nil {
			return driver.Event{}, false
		}
		return dialogRequest(d, run.displayTurn()), true
	}
	var m struct {
		Type, TurnID, ItemID, ToolCallID, ToolName, ID, Method string
		ParentToolCallID                                       string
		Aborted, IsError                                       bool
		Result                                                 json.RawMessage
		Args                                                   struct{ Command string }
		Message                                                struct {
			message
			StopReason string
		}
		AssistantMessageEvent struct{ Type, Delta string }
	}
	if json.Unmarshal(data, &m) != nil {
		return driver.Event{Kind: driver.BindingError, Text: "invalid Pi event"}, true
	}
	e := driver.Event{TurnID: m.TurnID, ItemID: m.ItemID}
	switch m.Type {
	// A Pi agent cycle can contain multiple internal model turns. Report one
	// user-run start/end pair; neither signal certifies a safe idle writer.
	case "agent_start":
		run.failed, run.active = false, true
		run.outcome = driver.NoTurnEvidence
		run.run++
		run.item = 1
		run.text.Reset()
		e.Kind = driver.TurnStarted
	case "auto_retry_start":
		run.failed, run.outcome = false, driver.NoTurnEvidence
		return e, false
	// agent_end can precede queued input and other post-processing. Only
	// agent_settled closes the unkeyed run; the actor still verifies idle.
	case "agent_settled":
		e.Kind, e.Outcome = driver.TurnEnded, run.outcome
		if m.Aborted {
			e.Outcome = driver.TurnInterrupted
		}
		run.active = false
		run.text.Reset()
		if run.failed || m.Aborted {
			e.Text = "turn_failed"
		}
	case "message_update":
		if !run.active || m.AssistantMessageEvent.Type != "text_delta" || run.text.Len()+len(m.AssistantMessageEvent.Delta) > 4<<20 {
			return e, false
		}
		run.text.WriteString(m.AssistantMessageEvent.Delta)
		e.Kind, e.Text, e.Display, e.TurnID, e.ItemID = driver.MessageUpdated, run.text.String(), &driver.DisplayUpdate{}, run.displayTurn(), run.displayItem()
	case "message_end":
		if m.Message.Role != "assistant" {
			return e, false
		}
		run.outcome = pirpc.AssistantOutcome(m.Message.StopReason)
		if run.outcome == driver.TurnFailed || run.outcome == driver.TurnInterrupted {
			run.failed = true
		}
		if !run.active {
			return e, false
		}
		e.Kind, e.Text, e.Display, e.TurnID, e.ItemID = driver.MessageUpdated, visible(m.Message.message), &driver.DisplayUpdate{Finished: true, Failed: run.failed}, run.displayTurn(), run.displayItem()
		run.item++
		run.text.Reset()
	case "tool_execution_start", "tool_execution_update", "tool_execution_end":
		if !run.active || m.ToolCallID == "" || m.ToolName == "" || m.ParentToolCallID != "" {
			return e, false
		}
		e.Kind, e.TurnID, e.ItemID = driver.ToolUpdated, run.displayTurn(), m.ToolCallID
		e.Display = &driver.DisplayUpdate{ToolName: m.ToolName, Command: m.Args.Command, Finished: m.Type == "tool_execution_end", Failed: m.IsError}
		if e.Display.Finished && len(m.Result) > 0 {
			var result struct {
				Details json.RawMessage
				IsError bool
			}
			if json.Unmarshal(m.Result, &result) == nil {
				e.Display.Failed = e.Display.Failed || result.IsError
				if len(result.Details) <= pirpc.MaxToolDetails {
					e.Display.Details = result.Details
				}
			}
		}

	default:
		return e, false
	}
	return e, true
}
