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
	// Preflight may refuse the prompt before CallWritten takes ownership.
	defer func() {
		if written != nil {
			close(written)
		}
	}()
	notWritten := driver.Receipt{State: driver.NotWritten}
	if err := b.check(ctx); err != nil {
		return notWritten, err
	}
	if !b.sending.TryLock() {
		return notWritten, driver.ErrBusy
	}
	preflight := true
	defer func() {
		if preflight {
			b.sending.Unlock()
		}
	}()
	if input.OperationID == "" || strings.TrimSpace(input.Text) == "" && len(input.Images) == 0 {
		return notWritten, errors.New("Pi input requires operation ID and content")
	}
	if err := b.verify(ctx); err != nil {
		return notWritten, safeBindingError(err)
	}
	if err := b.check(ctx); err != nil {
		return notWritten, err
	}
	cmd := map[string]any{"type": "prompt", "message": input.Text}
	switch input.Intent {
	case "", "steer":
		cmd["streamingBehavior"] = "steer"
	case "followUp":
		cmd["streamingBehavior"] = "followUp"
	case "next": // Without a busy behavior a racing native run must reject the prompt.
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
	if len(input.Images) > 0 {
		images := make([]map[string]string, 0, len(input.Images))
		for _, im := range input.Images {
			images = append(images, map[string]string{"type": "image", "mimeType": im.MIMEType, "data": im.Data})
		}
		cmd["images"] = images
	}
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
	signal := make(chan struct{})
	type response struct {
		data json.RawMessage
		id   string
		err  error
	}
	reply := make(chan response, 1)
	go func() { data, id, e := b.c.CallWrittenID(ctx, cmd, signal); reply <- response{data, id, e} }()
	<-signal
	b.sending.Unlock()
	preflight = false
	if written != nil {
		close(written)
		written = nil
	}
	resp := <-reply
	err := resp.err
	if err != nil {
		var rejected *rpc.ResponseError
		if errors.As(err, &rejected) {
			return driver.Receipt{State: driver.Rejected}, errors.New("Pi rejected prompt")
		}
		return driver.Receipt{State: driver.Unknown}, errors.Join(driver.ErrDeliveryUnknown, ctx.Err())
	}
	r := driver.Receipt{State: driver.Accepted, AckID: resp.id}
	switch pirpc.Disposition(resp.data) {
	case "handled":
		r.AckID = handledAckPrefix + resp.id
		return r, nil
	case "queued": // Native queue admission, not start or input readback.
		r.AckID = "pi:queued:" + resp.id
		return r, nil
	case "started": // The only receipt for which a prefix input might exist.
	default:
		return driver.Receipt{State: driver.Unknown, AckID: resp.id}, driver.ErrDeliveryUnknown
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
	_, err := b.c.Call(ctx, map[string]any{"type": "abort"})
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
	// Keep draining the RPC stream while a selected-leaf readback is pending.
	// There is at most one reader and one coalesced request per binding.
	ctx, cancel := context.WithCancel(context.Background())
	probes := make(chan string, 1)
	proven := make(chan driver.Event, 1)
	joined := make(chan struct{})
	go func() { defer close(joined); b.proveLeaves(ctx, probes, proven) }()
	defer func() { cancel(); <-joined }()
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
	publish := func(e driver.Event, received time.Time) bool {
		if e.Kind == driver.ApprovalRequested {
			if d := e.Dialog; d.TimeoutMS > 0 && int64(d.TimeoutMS) <= int64(30*24*time.Hour/time.Millisecond) {
				// Account for time spent in the bounded unauthenticated startup buffer.
				remaining := time.Until(received.Add(time.Duration(d.TimeoutMS) * time.Millisecond)).Milliseconds()
				if remaining <= 0 {
					return true
				}
				d.TimeoutMS = int(remaining)
			}
			if !b.track(e) {
				b.dialogs.clear()
				return emit(driver.Event{Kind: driver.BindingError, Text: "Pi dialog identity unavailable"})
			}
		}
		return emit(e)
	}
	for _, e := range initial {
		if !publish(e.event, e.received) {
			return
		}
	}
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
			if raw.Err != nil {
				b.dialogs.clear()
				if !emit(driver.Event{Kind: driver.BindingError, Text: "Pi RPC stream error"}) {
					return
				}
				continue
			}
			if e, ok := events.translate(raw.Data); ok {
				if e.Kind == driver.TurnEnded {
					for _, end := range b.dialogs.clear() {
						if !emit(end) {
							return
						}
					}
				}
				if !publish(e, time.Now()) {
					return
				}
				if e.Kind == driver.TurnEnded {
					select {
					case <-probes:
					default:
					}
					probes <- events.displayTurn()
				}
			}
		}
	}
}

// Pi reports a failed/aborted assistant separately from its run boundary.
// Preserve that outcome through agent_end/agent_settled without forwarding
// the optional native error text. Only the next run can reset it.
type runEvents struct {
	failed, active bool
	run, item      uint64
	text           strings.Builder
}

func (r *runEvents) displayTurn() string { return fmt.Sprintf("pi:display:%d", r.run) }
func (r *runEvents) displayItem() string { return fmt.Sprintf("%s:%d", r.displayTurn(), r.item) }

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
		Aborted, IsError                                       bool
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
		run.run++
		run.item = 1
		run.text.Reset()
		e.Kind = driver.TurnStarted
	// agent_end can precede queued input and other post-processing. Only
	// agent_settled closes the unkeyed run; the actor still verifies idle.
	case "agent_settled":
		e.Kind = driver.TurnEnded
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
		if m.Message.Role == "assistant" && (m.Message.StopReason == "error" || m.Message.StopReason == "aborted") {
			run.failed = true
		}
		if !run.active {
			return e, false
		}
		e.Kind, e.Text, e.Display, e.TurnID, e.ItemID = driver.MessageUpdated, visible(m.Message.message), &driver.DisplayUpdate{Finished: true, Failed: run.failed}, run.displayTurn(), run.displayItem()
		run.item++
		run.text.Reset()
	case "tool_execution_start", "tool_execution_update", "tool_execution_end":
		if !run.active || m.ToolCallID == "" || m.ToolName == "" {
			return e, false
		}
		e.Kind, e.TurnID, e.ItemID = driver.ToolUpdated, run.displayTurn(), m.ToolCallID
		e.Display = &driver.DisplayUpdate{ToolName: m.ToolName, Command: m.Args.Command, Finished: m.Type == "tool_execution_end", Failed: m.IsError}

	default:
		return e, false
	}
	return e, true
}
