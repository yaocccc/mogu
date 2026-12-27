package questionnaire

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestFormSingleQuestionDirectSubmitAndValidation(t *testing.T) {
	items := []Item{{
		Text:     "Pick engine?",
		Label:    "Engine",
		NoCustom: true,
		Options: []Option{
			{Value: "pg", Label: "PostgreSQL", Description: "Relational database"},
			{Value: "sqlite", Label: "SQLite", Description: "Embedded file database"},
		},
	}}
	f := NewForm(items, func(answers [][]string) error {
		if len(answers) == 1 && len(answers[0]) == 1 && answers[0][0] == "sqlite" {
			return errors.New("sqlite not allowed here")
		}
		return nil
	})
	ev := f.Prompt("q1", "t1", "i1", "op1", 30000, false)
	d := ev.Dialog
	require.That(t, d.Form && !d.CanApproveOnce && d.ApprovalType == "" && d.TimeoutMS == 30000, d)
	require.That(t, d.Method == "select" && d.Title == "Engine" && slices.Equal(d.Options, []string{"PostgreSQL", "SQLite"}), d)
	require.That(t, d.Questionnaire != nil && len(d.Questionnaire.Questions) == 1 && d.Questionnaire.Active == 0, d.Questionnaire)
	q := d.Questionnaire.Questions[0]
	require.That(t, q.NoCustom && slices.Equal(q.OptionDescriptions, []string{"Relational database", "Embedded file database"}), q)

	// Custom text and review page navigation are rejected on strict single question.
	require.That(t, errors.Is(f.Validate(&driver.Answer{ID: "q1", Answer: &view.QuestionAnswer{Custom: []string{"mysql"}}}), driver.ErrAnswerNotWritten))
	require.That(t, errors.Is(f.Validate(&driver.Answer{ID: "q1", Page: new(1)}), driver.ErrAnswerNotWritten))
	require.That(t, errors.Is(f.Validate(&driver.Answer{ID: "q1", ApproveOnce: true}), driver.ErrAnswerNotWritten))

	// Invalid answer re-prompts question 0 with Problem instead of submitting.
	bad := driver.Answer{ID: "q1", Answer: &view.QuestionAnswer{Choices: []string{"SQLite"}}}
	require.NoError(t, f.Validate(&bad))
	step, ans := f.Advance(&bad)
	require.That(t, step == StepContinue && ans == nil, step, ans)
	ev2 := f.Prompt("q2", "t1", "i1", "op1", 25000, false)
	require.That(t, ev2.Dialog.Questionnaire.Active == 0 && ev2.Dialog.Questionnaire.Problem == "sqlite not allowed here", ev2.Dialog.Questionnaire)
	require.That(t, strings.Contains(ev2.Dialog.Message, "sqlite not allowed here"), ev2.Dialog.Message)

	// Valid answer submits directly with original wire value, skipping review.
	good := driver.Answer{ID: "q2", Answer: &view.QuestionAnswer{Choices: []string{"PostgreSQL"}}}
	require.NoError(t, f.Validate(&good))
	step, ans = f.Advance(&good)
	require.That(t, step == StepSubmit && len(ans) == 1 && slices.Equal(ans[0], []string{"pg"}), step, ans)
}

func TestFormMultiQuestionOptionalAndDefaults(t *testing.T) {
	items := []Item{
		{
			Text:        "Select features?",
			Label:       "Features",
			MultiSelect: true,
			NoCustom:    true,
			Options: []Option{
				{Value: "auth", Label: "Auth"},
				{Value: "cache", Label: "Cache"},
			},
			Default: []string{"auth"},
		},
		{
			Text:     "Extra notes?",
			Label:    "Notes",
			Optional: true,
		},
	}
	f := NewForm(items, nil)
	ev := f.Prompt("q1", "t1", "i1", "", 0, false)
	q0 := ev.Dialog.Questionnaire.Questions[0]
	require.That(t, q0.Answer != nil && slices.Equal(q0.Answer.Choices, []string{"Auth"}), q0)

	// Jump directly to review: required Q1 already has default, Q2 is optional -> submittable!
	toReview := driver.Answer{ID: "q1", Page: new(2)}
	require.NoError(t, f.Validate(&toReview))
	step, _ := f.Advance(&toReview)
	require.That(t, step == StepContinue)
	rev := f.Prompt("q2", "t1", "i1", "", 0, false)
	require.That(t, rev.Dialog.Internal && rev.Dialog.Questionnaire.Active == 2 && rev.Dialog.Questionnaire.Submit == ConfirmAnswers, rev.Dialog)
	require.That(t, strings.Contains(rev.Dialog.Message, "(skipped)"), rev.Dialog.Message)

	// Visit optional Q2, save a note, then clear/skip it.
	toQ2 := driver.Answer{ID: "q2", Page: new(1)}
	require.NoError(t, f.Validate(&toQ2))
	step, _ = f.Advance(&toQ2)
	require.That(t, step == StepContinue)
	evQ2 := f.Prompt("q3", "t1", "i1", "", 0, false)
	require.That(t, evQ2.Dialog.Questionnaire.Active == 1 && evQ2.Dialog.Questionnaire.Questions[1].Optional, evQ2.Dialog)

	note := driver.Answer{ID: "q3", Answer: &view.QuestionAnswer{Custom: []string{"remember X"}}}
	require.NoError(t, f.Validate(&note))
	step, _ = f.Advance(&note)
	require.That(t, step == StepContinue)
	evRev := f.Prompt("q4", "t1", "i1", "", 0, false)
	require.That(t, evRev.Dialog.Questionnaire.Active == 2 && strings.Contains(evRev.Dialog.Message, "remember X"), evRev.Dialog)

	// Clear optional Q2 back to skipped and submit.
	_, _ = f.Advance(&driver.Answer{ID: "q4", Page: new(1)})
	_ = f.Prompt("q5", "t1", "i1", "", 0, false)
	skip := driver.Answer{ID: "q5", Answer: &view.QuestionAnswer{}}
	require.NoError(t, f.Validate(&skip))
	step, _ = f.Advance(&skip)
	require.That(t, step == StepContinue)
	evRev2 := f.Prompt("q6", "t1", "i1", "", 0, false)
	require.That(t, evRev2.Dialog.Questionnaire.Active == 2 && evRev2.Dialog.Questionnaire.Submit == ConfirmAnswers, evRev2.Dialog)

	submit := driver.Answer{ID: "q6", Value: new(ConfirmAnswers)}
	require.NoError(t, f.Validate(&submit))
	step, ans := f.Advance(&submit)
	require.That(t, step == StepSubmit && len(ans) == 2 && slices.Equal(ans[0], []string{"auth"}) && ans[1] == nil, step, ans)
}

func TestFormReviewEscapesAnswersOnce(t *testing.T) {
	f := NewForm([]Item{
		{Text: "Pick?", Options: []Option{{Value: "a", Label: `"A"`}}},
		{Text: "Notes?"},
	}, nil)
	label := f.Prompt("q1", "", "", "", 0, false).Dialog.Options[0]
	pick := driver.Answer{ID: "q1", Answer: &view.QuestionAnswer{Choices: []string{label}}}
	require.NoError(t, f.Validate(&pick))
	f.Advance(&pick)
	f.Prompt("q2", "", "", "", 0, false)
	note := driver.Answer{ID: "q2", Answer: &view.QuestionAnswer{Custom: []string{"x\u200by"}}}
	require.NoError(t, f.Validate(&note))
	f.Advance(&note)

	review := f.Prompt("review", "", "", "", 0, false).Dialog
	require.That(t, strings.Contains(review.Message, "• "+label+"\n"), review.Message)
	require.That(t, strings.Contains(review.Message, `• "x\u200by"`), review.Message)
	submit := driver.Answer{ID: "review", Value: new(ConfirmAnswers)}
	require.NoError(t, f.Validate(&submit))
	step, ans := f.Advance(&submit)
	require.That(t, step == StepSubmit && len(ans) == 2 && slices.Equal(ans[0], []string{"a"}) && slices.Equal(ans[1], note.Answer.Custom), ans)
}

func TestFormSingleOptionalSkipAndCancel(t *testing.T) {
	f := NewForm([]Item{{Text: "Optional note?", Optional: true}}, nil)
	_ = f.Prompt("q1", "", "i1", "op1", 0, false)
	skip := driver.Answer{ID: "q1", Answer: &view.QuestionAnswer{}}
	require.NoError(t, f.Validate(&skip))
	step, ans := f.Advance(&skip)
	require.That(t, step == StepSubmit && len(ans) == 1 && ans[0] == nil, step, ans)

	f2 := NewForm([]Item{{Text: "Pick?", Options: []Option{{Value: "a"}}, NoCustom: true}}, nil)
	_ = f2.Prompt("q2", "", "i2", "op1", 0, false)
	cancel := driver.Answer{ID: "q2", Cancelled: true}
	require.NoError(t, f2.Validate(&cancel))
	step, ans = f2.Advance(&cancel)
	require.That(t, step == StepCancel && ans == nil, step, ans)
}
