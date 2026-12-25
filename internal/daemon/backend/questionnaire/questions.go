package questionnaire

import (
	"context"
	"crypto/rand"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/mcp/askquestion"
)

// The binding pump serializes questions, answers and withdrawals with writer
// lifecycle events. Neither the actor nor the pump waits for a user.
type Inbox chan Command

type Command struct {
	start  *mcpRequest
	Answer *driver.Answer // nil for a writer interrupt
	ack    chan error
	ctx    context.Context
	Retry  bool // verification failed before admission; never apply the answer
}

// StartCancelled reports whether a queued new call has been withdrawn.
func (c Command) StartCancelled() bool {
	return c.start != nil && c.start.ctx.Err() != nil
}

// Reject completes an unhandled command without touching the active call.
func (c Command) Reject() {
	if c.start != nil {
		close(c.start.result)
	} else if c.ack != nil {
		c.ack <- driver.ErrClosed
	}
}

type mcpRequest struct {
	ctx    context.Context
	form   *Form
	result chan askquestion.Response
}

func (in Inbox) Ask(ctx context.Context, _ string, items []askquestion.Question) (askquestion.Response, error) {
	formItems := make([]Item, len(items))
	for i, item := range items {
		opts := make([]Option, len(item.Options))
		for j, v := range item.Options {
			opts[j] = Option{Value: v}
		}
		formItems[i] = Item{
			Text:        item.Text,
			Label:       item.Label,
			Options:     opts,
			MultiSelect: item.MultiSelect,
		}
	}
	form := NewForm(formItems, func(answers [][]string) error {
		return (askquestion.Response{Answers: answers}).Validate(items)
	})
	q := &mcpRequest{ctx: ctx, form: form, result: make(chan askquestion.Response, 1)}
	select {
	case in <- Command{start: q}:
	case <-ctx.Done():
		return askquestion.Response{}, ctx.Err()
	}
	select {
	case r, ok := <-q.result:
		if !ok {
			return askquestion.Response{}, driver.ErrClosed
		}
		return r, nil
	case <-ctx.Done():
		return askquestion.Response{}, ctx.Err()
	}
}

func (in Inbox) Send(ctx context.Context, cmd Command, done, joined <-chan struct{}) error {
	cmd.ack, cmd.ctx = make(chan error, 1), ctx
	// Even after a verification timeout, only the pump knows if the exact
	// occurrence is still pending and a manual retry can safely be offered.
	var stop <-chan struct{}
	if cmd.Answer == nil {
		stop = ctx.Done()
	}
	select {
	case in <- cmd:
		select {
		case err := <-cmd.ack:
			return err
		case <-joined:
			return driver.ErrClosed
		}
	case <-stop:
		return ctx.Err()
	case <-done:
		return driver.ErrClosed
	case <-joined:
		return driver.ErrClosed
	}
}

func (p *Pump) Cancelled() <-chan struct{} {
	if p.active == nil {
		return nil
	}
	return p.active.ctx.Done()
}

type Pump struct {
	active *mcpRequest
	staged *Command
	fence  uint64
	Emit   func(driver.Event) bool
}

// Inbox yields in when no command is staged behind an event fence.
func (p *Pump) Inbox(in Inbox) Inbox {
	if p.staged != nil {
		return nil
	}
	return in
}

// Stage holds a command until the pump's ingress counter reaches fence.
func (p *Pump) Stage(cmd Command, fence uint64) {
	p.staged, p.fence = &cmd, fence
}

// TakeReady returns and clears the staged command once processed reaches its fence.
func (p *Pump) TakeReady(processed uint64) *Command {
	if p.staged == nil || processed < p.fence {
		return nil
	}
	cmd := p.staged
	p.staged = nil
	return cmd
}

func (p *Pump) Withdraw() bool {
	return p.Handle(Command{}, "")
}

// Close releases any staged or active commands when the pump exits without
// emitting events onto a closing stream. Safe to call after Withdraw.
func (p *Pump) Close() {
	if p.staged != nil {
		p.staged.Reject()
		p.staged = nil
	}
	if p.active != nil {
		close(p.active.result)
		p.active = nil
	}
}

// Only the pump changes the active occurrence. A new start may race the
// previous call's context cancellation, but never its answer (Tool rejects
// overlapping calls). Always withdraw the old occurrence before showing more.
func (p *Pump) Handle(cmd Command, turn string) bool {
	q, next := p.active, cmd.start
	input := false
	if cmd.Answer != nil {
		if err := q.validate(cmd.Answer); err != nil {
			cmd.ack <- err
			return true
		}
		if cmd.Retry || cmd.ctx.Err() != nil {
			cmd.ack <- driver.ErrAnswerNotWritten
			return true
		}
		step, answers := q.form.Advance(cmd.Answer)
		switch step {
		case StepContinue:
			next, input, turn = q, false, q.form.Current().TurnID
		case StepFreeText:
			next, input, turn = q, true, q.form.Current().TurnID
		case StepSubmit:
			q.result <- askquestion.Response{Answers: answers}
		case StepCancel:
			q.result <- askquestion.Response{Cancelled: true}
		}
	}
	if cmd.ack != nil {
		cmd.ack <- nil
	}
	// Release active ownership before closing or emitting so teardown paths
	// (Withdraw/Close) never close a result channel twice or withdraw a prompt
	// that failed to publish.
	p.active = nil
	if q != nil {
		if q != next {
			close(q.result)
		}
		end := q.form.Current()
		end.Kind = driver.ApprovalEnded
		if !p.Emit(end) {
			if next != nil {
				close(next.result)
			}
			return false
		}
	}
	if next == nil {
		return true
	}
	id := "mcp:" + rand.Text()
	if !p.Emit(next.form.Prompt(id, turn, id, "", 0, input)) {
		close(next.result)
		return false
	}
	p.active = next
	return true
}

func (q *mcpRequest) validate(a *driver.Answer) error {
	if q == nil || q.ctx.Err() != nil {
		return driver.ErrClosed
	}
	cur := q.form.Current()
	if cur.Dialog == nil || a.ID != cur.Dialog.ID || a.TurnID != cur.TurnID || a.ItemID != cur.ItemID {
		return driver.ErrClosed
	}
	return q.form.Validate(a)
}
