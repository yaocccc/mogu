package questionnaire

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/view"
)

const ConfirmAnswers = "Confirm and send"

// Option pairs a backend wire value with its display label and optional description.
type Option struct {
	Value       string
	Label       string
	Description string
}

// Item describes one backend-neutral question inside a Form.
type Item struct {
	Text        string
	Label       string
	Options     []Option
	MultiSelect bool
	NoCustom    bool     // forbid free-text when Options is non-empty
	Optional    bool     // allow submitting without an answer
	Default     []string // optional pre-populated wire values
}

// Step is the transition produced by Form.Advance.
type Step uint8

const (
	StepContinue Step = iota // show the next page, review, or single-question validation problem
	StepFreeText             // fallback client picked "Other…"; show plain input dialog
	StepSubmit               // questionnaire complete; answers are ready to send to the backend
	StepCancel               // user cancelled the questionnaire
)

// Form is a backend-agnostic interactive questionnaire state machine.
// Single-question forms submit directly on answer (or re-prompt with Problem
// if Validate fails). Multi-question forms finish on an internal Review step.
type Form struct {
	message  string
	items    []Item
	validate func([][]string) error

	index   int             // 0..len(items)-1, or len(items) for review when len(items) > 1
	answers [][]string      // nil = unanswered/skipped; non-nil = wire values in option/input order
	pages   []view.Question // display snapshots (never mutate published Answer pointers)
	labels  [][]string      // per-item option display labels parallel to kept option values
	values  [][]string      // per-item option wire values parallel to labels
	problem string          // single-question validation error shown on re-prompt
	current driver.Event
}

// NewForm builds a Form from validated backend-neutral items.
func NewForm(items []Item, validate func([][]string) error) *Form {
	f := &Form{
		items:    slices.Clone(items),
		validate: validate,
		answers:  make([][]string, len(items)),
		pages:    make([]view.Question, 0, len(items)),
		labels:   make([][]string, len(items)),
		values:   make([][]string, len(items)),
	}
	for i, item := range f.items {
		noCustom := item.NoCustom && len(item.Options) > 0
		page := view.Question{
			Question:    QuestionText(item.Text),
			Label:       QuestionText(item.Label),
			MultiSelect: item.MultiSelect,
			NoCustom:    noCustom,
			Optional:    item.Optional,
		}
		var descs []string
		hasDesc := false
		for _, opt := range item.Options {
			rawLabel := cmp.Or(opt.Label, opt.Value)
			label := AnswerLabel(rawLabel)
			if label == "" || slices.Contains(page.Options, label) {
				continue
			}
			page.Options = append(page.Options, label)
			f.labels[i] = append(f.labels[i], label)
			f.values[i] = append(f.values[i], opt.Value)
			desc := QuestionText(opt.Description)
			descs = append(descs, desc)
			if desc != "" {
				hasDesc = true
			}
		}
		if hasDesc {
			page.OptionDescriptions = descs
		}
		if len(page.Options) == 0 {
			page.NoCustom = false
		}
		f.pages = append(f.pages, page)
		if len(item.Default) > 0 {
			f.applyDefault(i, item.Default)
		}
	}
	return f
}

func (f *Form) applyDefault(idx int, defaults []string) {
	item := f.items[idx]
	page := &f.pages[idx]
	saved := &view.QuestionAnswer{}
	var vals []string
	for j, wireVal := range f.values[idx] {
		if slices.Contains(defaults, wireVal) {
			label := f.labels[idx][j]
			if !slices.Contains(saved.Choices, label) {
				saved.Choices = append(saved.Choices, label)
				vals = append(vals, wireVal)
			}
		}
	}
	maxCustom := 16 << 10
	if item.MultiSelect {
		maxCustom = 8192
	}
	if !page.NoCustom {
		for _, raw := range defaults {
			if slices.Contains(f.values[idx], raw) {
				continue
			}
			clean := CleanAnswer(raw)
			if strings.TrimSpace(clean) == "" || slices.Contains(vals, clean) {
				continue
			}
			vals = append(vals, clean)
			if len(clean) <= maxCustom {
				saved.Custom = append(saved.Custom, clean)
			}
		}
	}
	if !item.MultiSelect && len(vals) > 1 {
		vals = vals[:1]
		if len(saved.Choices) > 0 {
			saved.Choices = saved.Choices[:1]
			saved.Custom = nil
		} else if len(saved.Custom) > 0 {
			saved.Custom = saved.Custom[:1]
		}
	}
	if len(vals) > 0 {
		f.answers[idx] = vals
		page.Answer = saved
	}
}

// SetMessage attaches optional top-level context shown across all pages of the form.
func (f *Form) SetMessage(msg string) {
	f.message = QuestionText(msg)
}

// Current returns the most recently emitted ApprovalRequested event.
func (f *Form) Current() driver.Event { return f.current }

// Prompt builds and records the next ApprovalRequested event for this form.
func (f *Form) Prompt(id, turn, itemID, op string, timeoutMS int, freeText bool) driver.Event {
	d := &driver.Dialog{ID: id, Form: true, TimeoutMS: timeoutMS}
	if !freeText {
		d.Questionnaire = &view.Questionnaire{
			Message:   f.message,
			Active:    f.index,
			Questions: slices.Clone(f.pages),
			Problem:   f.problem,
		}
	}
	if len(f.items) > 1 && f.index == len(f.items) {
		f.review(d)
	} else {
		f.question(d, freeText)
	}
	f.current = driver.Event{
		Kind:        driver.ApprovalRequested,
		TurnID:      turn,
		OperationID: op,
		ItemID:      itemID,
		Dialog:      d,
	}
	return f.current
}

func (f *Form) question(d *driver.Dialog, freeText bool) {
	item := f.pages[f.index]
	d.Method = "input"
	if len(f.items) == 1 {
		d.Title = cmp.Or(item.Label, "Question")
	} else {
		d.Title = fmt.Sprintf("Question %d/%d", f.index+1, len(f.items))
	}
	d.Message, d.Question = item.Question, item.Question
	if f.message != "" && f.message != item.Question {
		d.Message = f.message + "\n" + item.Question
	}
	if f.problem != "" {
		d.Message += "\n" + f.problem
	}
	// The underlying standard dialog also works for a client that renders
	// one question at a time without the optional questionnaire UI.
	if !freeText && len(item.Options) != 0 {
		d.Method = "select"
		d.Options = slices.Clone(item.Options)
		if !item.NoCustom {
			other := "Other…"
			for slices.Contains(item.Options, other) {
				other += "…"
			}
			d.Options = append(d.Options, other)
		}
	} else if item.Answer != nil && len(item.Answer.Custom) == 1 && item.Answer.Custom[0] == QuestionText(item.Answer.Custom[0]) {
		d.Prefill = item.Answer.Custom[0]
	}
}

func (f *Form) review(d *driver.Dialog) {
	// Never forward the user's collected answers to notification plugins.
	d.Method, d.Title, d.Internal = "select", "Review answers", true
	for i := range f.pages {
		d.Options = append(d.Options, fmt.Sprintf("Edit answer %d", i+1))
	}
	// Only a valid, size-bounded batch needs an escaped summary. Larger or
	// unfinished drafts remain editable without exceeding the dialog limit.
	for i, a := range f.answers {
		if len(a) == 0 && !f.items[i].Optional {
			d.Message = "Complete the remaining questions before sending."
			return
		}
	}
	if f.validate != nil {
		if err := f.validate(f.answers); err != nil {
			d.Questionnaire.Problem = err.Error()
			d.Message = "Edit your answers before sending: " + err.Error()
			return
		}
	}
	var summary strings.Builder
	for i, item := range f.pages {
		fmt.Fprintf(&summary, "%d. %s\n", i+1, item.Question)
		if len(f.answers[i]) == 0 {
			summary.WriteString("   • (skipped)\n")
			continue
		}
		custom := f.answers[i]
		if item.Answer != nil {
			// Saved choices are already display labels; custom text is not.
			for _, label := range item.Answer.Choices {
				fmt.Fprintf(&summary, "   • %s\n", label)
			}
			custom = item.Answer.Custom
		}
		for _, value := range custom {
			fmt.Fprintf(&summary, "   • %s\n", AnswerLabel(value))
		}
	}
	d.Message = strings.TrimSuffix(summary.String(), "\n")
	d.Questionnaire.Submit = ConfirmAnswers
	// Neither Enter on the initial selection nor clicking an edit can send.
	d.Options = append(d.Options, ConfirmAnswers)
}

// Validate checks a client answer payload against the active dialog.
// Callers verify occurrence identity (ID/TurnID/OperationID/ItemID/Source) before calling.
func (f *Form) Validate(a *driver.Answer) error {
	d := f.current.Dialog
	if d == nil {
		return driver.ErrNotFound
	}
	if a.Confirmed != nil || a.ApproveOnce {
		return driver.ErrAnswerNotWritten
	}
	if a.Answer != nil || a.Page != nil {
		if a.Value != nil || a.Cancelled || !driver.ValidQuestionReply(d.Questionnaire, a.Page, a.Answer) {
			return driver.ErrAnswerNotWritten
		}
		if a.Answer != nil {
			for _, value := range a.Answer.Custom {
				if strings.TrimSpace(CleanAnswer(value)) == "" {
					return driver.ErrAnswerNotWritten
				}
			}
		}
		return nil
	}
	if a.Cancelled == (a.Value != nil) || a.Value != nil && (strings.TrimSpace(CleanAnswer(*a.Value)) == "" ||
		d.Method == "select" && !slices.Contains(d.Options, *a.Value)) {
		return driver.ErrAnswerNotWritten
	}
	return nil
}

// Advance applies a validated answer and returns the next step.
func (f *Form) Advance(a *driver.Answer) (Step, [][]string) {
	f.problem = ""
	if a.Cancelled {
		return StepCancel, nil
	}
	if a.Page != nil {
		f.index = *a.Page
		return StepContinue, nil
	}
	d := f.current.Dialog
	if len(f.items) > 1 && f.index == len(f.items) {
		if *a.Value == ConfirmAnswers {
			return StepSubmit, cloneAnswers(f.answers)
		}
		f.index = slices.Index(d.Options, *a.Value)
		return StepContinue, nil
	}
	page := f.pages[f.index]
	answer := a.Answer
	if answer == nil {
		switch {
		case d.Method == "input":
			answer = &view.QuestionAnswer{Custom: []string{*a.Value}}
		case !page.NoCustom && *a.Value == d.Options[len(d.Options)-1]:
			return StepFreeText, nil
		default:
			answer = &view.QuestionAnswer{Choices: []string{*a.Value}}
		}
	}
	values, saved := f.computeSave(f.index, answer)
	if len(f.items) == 1 {
		candidate := [][]string{values}
		if f.validate != nil {
			if err := f.validate(candidate); err != nil {
				f.answers[0], f.pages[0].Answer = values, saved
				f.problem = err.Error()
				return StepContinue, nil
			}
		}
		return StepSubmit, candidate
	}
	f.answers[f.index], f.pages[f.index].Answer = values, saved
	// Visit the next unanswered question forward so optional trailing questions
	// are shown once; then wrap to any unanswered required question; then review.
	for i := f.index + 1; i < len(f.items); i++ {
		if f.answers[i] == nil {
			f.index = i
			return StepContinue, nil
		}
	}
	for i := 0; i < f.index; i++ {
		if f.answers[i] == nil && !f.items[i].Optional {
			f.index = i
			return StepContinue, nil
		}
	}
	f.index = len(f.items)
	return StepContinue, nil
}

func (f *Form) computeSave(idx int, a *view.QuestionAnswer) ([]string, *view.QuestionAnswer) {
	if len(a.Choices) == 0 && len(a.Custom) == 0 && f.items[idx].Optional {
		return nil, nil
	}
	// Preserve option order and original wire values, not click order or display
	// escapes. Snapshot answers are immutable and contain only display text.
	var values []string
	saved := &view.QuestionAnswer{}
	for j, label := range f.labels[idx] {
		if slices.Contains(a.Choices, label) && !slices.Contains(saved.Choices, label) {
			saved.Choices = append(saved.Choices, label)
			values = append(values, f.values[idx][j])
		}
	}
	maxCustom := 16 << 10
	if f.items[idx].MultiSelect {
		maxCustom = 8192
	}
	if !f.pages[idx].NoCustom {
		for _, value := range a.Custom {
			value = CleanAnswer(value)
			if slices.Contains(values, value) {
				continue
			}
			values = append(values, value)
			if len(value) <= maxCustom {
				saved.Custom = append(saved.Custom, value)
			}
		}
	}
	if len(saved.Choices) == 0 && len(saved.Custom) == 0 {
		saved = nil
	}
	return values, saved
}

func cloneAnswers(src [][]string) [][]string {
	out := make([][]string, len(src))
	for i, row := range src {
		out[i] = slices.Clone(row)
	}
	return out
}

// QuestionText strips bare CR and Unicode format characters forbidden by the
// public dialog contract while preserving ordinary newlines and tabs.
func QuestionText(s string) string {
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

// AnswerLabel quotes invisible format characters instead of merging distinct
// suggestions, and quotes literal quoted strings so they cannot alias escapes.
func AnswerLabel(value string) string {
	if strings.HasPrefix(value, "\"") || strings.ContainsFunc(value, func(r rune) bool { return unicode.Is(unicode.Cf, r) }) {
		return strconv.Quote(value)
	}
	return QuestionText(value)
}

// ValidText reports whether s is valid UTF-8 within maxBytes and contains no
// disallowed control or bidi override/embedding/isolate characters.
func ValidText(s string, maxBytes int, multiline bool) bool {
	if len(s) > maxBytes || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if multiline && (r == '\n' || r == '\r' || r == '\t') {
			continue
		}
		if unicode.IsControl(r) || r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069' {
			return false
		}
	}
	return true
}

// CleanAnswer removes control characters (except newline, CR and tab), bidi
// embeddings/overrides/isolates, and invalid UTF-8 sequences.
func CleanAnswer(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\r' && r != '\t' && (unicode.IsControl(r) || r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069') {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
}
