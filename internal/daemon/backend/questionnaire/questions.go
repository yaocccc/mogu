package questionnaire

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/mcp/askquestion"
	"github.com/yaocccc/mogu/internal/view"
)

// The binding pump serializes questions, answers and withdrawals with writer
// lifecycle events. Neither the actor nor the pump waits for a user.
type Inbox chan Command

type Command struct {
	start  *questionnaire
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

type questionnaire struct {
	ctx    context.Context
	items  []askquestion.Question
	result chan askquestion.Response

	// Pump-owned after admission.
	index   int // len(items) is the review step
	answers [][]string
	pages   []view.Question // replace answers rather than mutating published snapshots
	current driver.Event
}

func (in Inbox) Ask(ctx context.Context, _ string, items []askquestion.Question) (askquestion.Response, error) {
	q := &questionnaire{ctx: ctx, items: items, answers: make([][]string, len(items)), result: make(chan askquestion.Response, 1)}
	for _, item := range items {
		page := view.Question{Question: questionText(item.Text), Label: questionText(item.Label), MultiSelect: item.MultiSelect}
		for _, value := range item.Options {
			label := answerLabel(value)
			if !slices.Contains(page.Options, label) {
				page.Options = append(page.Options, label)
			}
		}
		q.pages = append(q.pages, page)
	}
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
	active *questionnaire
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
		if more, free := q.advance(cmd.Answer); more {
			next, input, turn = q, free, q.current.TurnID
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
		end := q.current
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
	if !p.Emit(next.prompt(turn, input)) {
		close(next.result)
		return false
	}
	p.active = next
	return true
}

// The public dialog contract excludes format characters and bare CR.
// Keep the original suggestion as the result, not the display label.
func questionText(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\r':
			return '\n'
		case unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, strings.ReplaceAll(s, "\r\n", "\n"))
}

// Quote invisible format characters instead of merging distinct suggestions.
// Quote literal quoted strings too so they cannot alias an escaped label.
func answerLabel(value string) string {
	if strings.HasPrefix(value, "\"") || strings.ContainsFunc(value, func(r rune) bool { return unicode.Is(unicode.Cf, r) }) {
		return strconv.Quote(value)
	}
	return questionText(value)
}

func (q *questionnaire) prompt(turn string, freeText bool) driver.Event {
	d := &driver.Dialog{ID: "mcp:" + rand.Text(), Form: true}
	if !freeText {
		d.Questionnaire = &view.Questionnaire{Active: q.index, Questions: slices.Clone(q.pages)}
	}
	if q.index == len(q.items) {
		q.review(d)
	} else {
		q.question(d, freeText)
	}
	q.current = driver.Event{Kind: driver.ApprovalRequested, TurnID: turn, ItemID: d.ID, Dialog: d}
	return q.current
}

func (q *questionnaire) question(d *driver.Dialog, freeText bool) {
	item := q.pages[q.index]
	d.Method = "input"
	d.Title = fmt.Sprintf("Question %d/%d", q.index+1, len(q.items))
	d.Message, d.Question = item.Question, item.Question
	// The underlying standard dialog also works for a client that renders
	// one question at a time without the optional questionnaire UI.
	if !freeText && len(item.Options) != 0 {
		d.Method = "select"
		other := "Other…"
		for slices.Contains(item.Options, other) {
			other += "…"
		}
		d.Options = append(slices.Clone(item.Options), other)
	} else if item.Answer != nil && len(item.Answer.Custom) == 1 && item.Answer.Custom[0] == questionText(item.Answer.Custom[0]) {
		d.Prefill = item.Answer.Custom[0]
	}
}

const confirmAnswers = "Confirm and send"

func (q *questionnaire) review(d *driver.Dialog) {
	// Never forward the user's collected answers to notification plugins.
	d.Method, d.Title, d.Internal = "select", "Review answers", true
	for i := range q.pages {
		d.Options = append(d.Options, fmt.Sprintf("Edit answer %d", i+1))
	}
	// Only a valid, size-bounded batch needs an escaped summary. Larger or
	// unfinished drafts remain editable without exceeding the dialog limit.
	for _, a := range q.answers {
		if len(a) == 0 {
			d.Message = "Complete the remaining questions before sending."
			return
		}
	}
	if err := (askquestion.Response{Answers: q.answers}).Validate(q.items); err != nil {
		d.Questionnaire.Problem = err.Error()
		d.Message = "Edit your answers before sending: " + err.Error()
		return
	}
	var summary strings.Builder
	for i, item := range q.pages {
		fmt.Fprintf(&summary, "%d. %s\n", i+1, item.Question)
		for _, value := range q.answers[i] {
			fmt.Fprintf(&summary, "   • %s\n", answerLabel(value))
		}
	}
	d.Message = strings.TrimSuffix(summary.String(), "\n")
	d.Questionnaire.Submit = confirmAnswers
	// Neither Enter on the initial selection nor clicking an edit can send.
	d.Options = append(d.Options, confirmAnswers)
}

func (q *questionnaire) validate(a *driver.Answer) error {
	if q == nil || q.ctx.Err() != nil || a.ID != q.current.Dialog.ID || a.TurnID != q.current.TurnID || a.ItemID != q.current.ItemID {
		return driver.ErrClosed
	}
	d := q.current.Dialog
	if a.Confirmed != nil || a.ApproveOnce {
		return driver.ErrAnswerNotWritten
	}
	if a.Answer != nil || a.Page != nil {
		if a.Value != nil || a.Cancelled || !driver.ValidQuestionReply(d.Questionnaire, a.Page, a.Answer) {
			return driver.ErrAnswerNotWritten
		}
		if a.Answer != nil {
			for _, value := range a.Answer.Custom {
				if strings.TrimSpace(askquestion.CleanAnswer(value)) == "" {
					return driver.ErrAnswerNotWritten
				}
			}
		}
		return nil
	}
	if a.Cancelled == (a.Value != nil) || a.Value != nil && (strings.TrimSpace(askquestion.CleanAnswer(*a.Value)) == "" ||
		d.Method == "select" && !slices.Contains(d.Options, *a.Value)) {
		return driver.ErrAnswerNotWritten
	}
	return nil
}

// Every step retires the previous dialog ID, including edits and their
// subsequent review. Only an explicit send on the current review releases data.
func (q *questionnaire) advance(a *driver.Answer) (more, freeText bool) {
	if a.Cancelled {
		q.result <- askquestion.Response{Cancelled: true}
		return false, false
	}
	if a.Page != nil {
		q.index = *a.Page
		return true, false
	}
	d := q.current.Dialog
	if q.index == len(q.items) {
		if *a.Value == confirmAnswers {
			q.result <- askquestion.Response{Answers: q.answers}
			return false, false
		}
		q.index = slices.Index(d.Options, *a.Value)
		return true, false
	}
	answer := a.Answer
	if answer == nil {
		switch {
		case d.Method == "input":
			answer = &view.QuestionAnswer{Custom: []string{*a.Value}}
		case *a.Value == d.Options[len(d.Options)-1]:
			return true, true
		default:
			answer = &view.QuestionAnswer{Choices: []string{*a.Value}}
		}
	}
	q.save(answer)
	// Tabs allow out-of-order answers. Visit the next unfinished question,
	// wrapping around; a completed batch always returns to review.
	for offset := 1; offset < len(q.items); offset++ {
		i := (q.index + offset) % len(q.items)
		if q.answers[i] == nil {
			q.index = i
			return true, false
		}
	}
	q.index = len(q.items)
	return true, false
}

func (q *questionnaire) save(a *view.QuestionAnswer) {
	// Preserve option order and original values, not click order or display
	// escapes. Snapshot answers are immutable and contain only display text.
	var values []string
	saved := &view.QuestionAnswer{}
	for _, value := range q.items[q.index].Options {
		label := answerLabel(value)
		if slices.Contains(a.Choices, label) && !slices.Contains(saved.Choices, label) {
			saved.Choices = append(saved.Choices, label)
			values = append(values, value)
		}
	}
	for _, value := range a.Custom {
		value = askquestion.CleanAnswer(value)
		if slices.Contains(values, value) {
			continue
		}
		values = append(values, value)
		if len(value) <= 8192 {
			saved.Custom = append(saved.Custom, value)
		}
	}
	q.answers[q.index], q.pages[q.index].Answer = values, saved
}
