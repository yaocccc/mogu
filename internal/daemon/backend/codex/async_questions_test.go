//go:build unix

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/codex/rpc"
	"github.com/yaocccc/mogu/internal/daemon/backend/questionnaire"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestCodexAsyncQuestionsParsingAndDedup(t *testing.T) {
	t.Run("started and completed emit single prompt", func(t *testing.T) {
		b := binding{
			src:        driver.Source{Epoch: 1, Key: driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}},
			active:     "turn",
			events:     make(chan driver.Event, 8),
			items:      map[string]streamItem{},
			dialogWake: make(chan struct{}, 1),
		}
		body := json.RawMessage(`{"threadId":"thread","turnId":"turn","item":{"type":"agentMessage","id":"call_1","delivery":"async","phase":"final_answer","text":"Which database?\n- PostgreSQL\n- SQLite","questions":[{"title":"Which database?","options":["PostgreSQL","SQLite"]},{"title":"Any constraints?","options":null}]}}`)
		require.That(t, b.event(rpc.Event{Method: "item/started", Params: body}), "started")
		require.That(t, len(b.events) == 1, "item/started should emit only MessageUpdated")
		evStart := <-b.events
		require.That(t, evStart.Kind == driver.MessageUpdated && !evStart.Display.Finished, evStart)

		require.That(t, b.event(rpc.Event{Method: "item/completed", Params: body}), "completed")
		require.That(t, len(b.events) == 2, "item/completed should emit MessageUpdated and one ApprovalRequested")
		evMsg := <-b.events
		evAsk := <-b.events
		require.That(t, evMsg.Kind == driver.MessageUpdated && !evMsg.Display.Finished, evMsg)
		require.That(t, evAsk.Kind == driver.ApprovalRequested && evAsk.TurnID == "turn" && evAsk.ItemID == "call_1" && evAsk.Dialog != nil && evAsk.Dialog.Form && evAsk.Dialog.TimeoutMS == 0, evAsk)
		q := evAsk.Dialog.Questionnaire
		require.That(t, q != nil && len(q.Questions) == 2 && q.Active == 0, q)
		require.That(t, q.Questions[0].Question == "Which database?" && slices.Equal(q.Questions[0].Options, []string{"PostgreSQL", "SQLite"}) && !q.Questions[0].NoCustom, q.Questions[0])
		require.That(t, q.Questions[1].Question == "Any constraints?" && len(q.Questions[1].Options) == 0 && !q.Questions[1].NoCustom, q.Questions[1])
	})

	t.Run("invalid async questions ignored without poisoning stream", func(t *testing.T) {
		for name, questions := range map[string]string{
			"empty_title":    `[{"title":"   ","options":["a"]}]`,
			"control_title":  `[{"title":"Bad\u0007title"}]`,
			"bidi_title":     `[{"title":"Bad\u202etitle"}]`,
			"empty_option":   `[{"title":"Pick","options":["ok"," "]}]`,
			"dup_option":     `[{"title":"Pick","options":["same","same"]}]`,
			"control_option": `[{"title":"Pick","options":["ok\u0007"]}]`,
			"too_many_qs":    `[` + strings.Repeat(`{"title":"Q"},`, 16) + `{"title":"Q17"}]`,
			"too_many_opts":  `[{"title":"Pick","options":[` + strings.Repeat(`"x",`, 16) + `"y"]}]`,
		} {
			t.Run(name, func(t *testing.T) {
				b := binding{
					src:    driver.Source{Epoch: 1, Key: driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}},
					active: "turn",
					events: make(chan driver.Event, 8),
					items:  map[string]streamItem{},
				}
				body := json.RawMessage(`{"threadId":"thread","turnId":"turn","item":{"type":"agentMessage","id":"call_bad","delivery":"async","text":"fallback","questions":` + questions + `}}`)
				require.That(t, b.event(rpc.Event{Method: "item/started", Params: body}), "started")
				<-b.events
				require.That(t, b.event(rpc.Event{Method: "item/completed", Params: body}), "completed must not poison stream")
				require.That(t, len(b.events) == 1, "invalid questions must not open dialog")
				ev := <-b.events
				require.That(t, ev.Kind == driver.MessageUpdated, ev)
			})
		}
	})

	t.Run("malformed questions json never terminates event pump", func(t *testing.T) {
		for name, tc := range map[string]struct {
			thread   string
			delivery string
			rawQs    string
		}{
			"options_as_objects": {
				thread:   "thread",
				delivery: `"async"`,
				rawQs:    `[{"title":"x","options":[{"label":"one"}]}]`,
			},
			"questions_as_string": {
				thread:   "thread",
				delivery: `"async"`,
				rawQs:    `"not-an-array"`,
			},
			"other_thread_malformed": {
				thread:   "other-thread",
				delivery: `"async"`,
				rawQs:    `[{"title":"x","options":[{"label":"one"}]}]`,
			},
			"non_async_malformed": {
				thread:   "thread",
				delivery: `""`,
				rawQs:    `[{"title":"x","options":[{"label":"one"}]}]`,
			},
		} {
			t.Run(name, func(t *testing.T) {
				b := binding{
					src:        driver.Source{Epoch: 1, Key: driver.NativeKey{Kind: "codex", Namespace: "test", ID: "thread"}},
					active:     "turn",
					events:     make(chan driver.Event, 8),
					items:      map[string]streamItem{},
					dialogWake: make(chan struct{}, 1),
				}
				body := json.RawMessage(`{"threadId":"` + tc.thread + `","turnId":"turn","item":{"type":"agentMessage","id":"call_mal","delivery":` + tc.delivery + `,"phase":"final_answer","text":"still alive","questions":` + tc.rawQs + `}}`)
				require.That(t, b.event(rpc.Event{Method: "item/started", Params: body}), "item/started must not kill pump")
				require.That(t, b.event(rpc.Event{Method: "item/completed", Params: body}), "item/completed must not kill pump")
				if tc.thread == "thread" {
					require.That(t, len(b.events) == 2, "expected only two MessageUpdated events, got", len(b.events))
					ev1, ev2 := <-b.events, <-b.events
					require.That(t, ev1.Kind == driver.MessageUpdated && ev2.Kind == driver.MessageUpdated && ev2.Text == "still alive", ev1, ev2)
				} else {
					require.That(t, len(b.events) == 0, "other thread must not emit events")
				}

				// Pump remains healthy: a subsequent valid async questionnaire opens exactly once.
				good := json.RawMessage(`{"threadId":"thread","turnId":"turn","item":{"type":"agentMessage","id":"call_ok","delivery":"async","phase":"final_answer","text":"Pick one","questions":[{"title":"Pick one","options":["A","B"]}]}}`)
				require.That(t, b.event(rpc.Event{Method: "item/started", Params: good}), "valid started")
				<-b.events
				require.That(t, b.event(rpc.Event{Method: "item/completed", Params: good}), "valid completed")
				require.That(t, len(b.events) == 2, "expected MessageUpdated + single ApprovalRequested")
				<-b.events
				ask := <-b.events
				require.That(t, ask.Kind == driver.ApprovalRequested && ask.ItemID == "call_ok", ask)
			})
		}
	})
}

func TestCodexAsyncQuestionSingleMultiCancelAndNonBlocking(t *testing.T) {
	t.Run("single question with options choice custom and retry", func(t *testing.T) {
		r, b := openConfigured(t, `{
			"holdTurn": true,
			"asyncQuestions": [{"title": "Which database?", "options": ["PostgreSQL", "SQLite"]}],
			"asyncContinueTool": true
		}`)
		rec, err := b.Send(t.Context(), input("start"))
		require.That(t, err == nil && rec.State == driver.Accepted, rec, err)

		// Verify async questionnaire opens AND agent continues running tools without waiting.
		var askEv driver.Event
		var toolDone bool
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		for askEv.Dialog == nil || !toolDone {
			select {
			case ev, ok := <-b.Events():
				require.That(t, ok, "stream closed early")
				if ev.Kind == driver.ApprovalRequested {
					askEv = ev
				}
				if ev.Kind == driver.ToolUpdated && ev.Display != nil && ev.Display.Finished && ev.Text == "still working" {
					toolDone = true
				}
			case <-ctx.Done():
				t.Fatalf("missing async prompt or continued tool (ask=%v, toolDone=%v)", askEv.Dialog != nil, toolDone)
			}
		}

		// Normal turn/steer MUST still work while the async questionnaire is open.
		steerIn := input("also check migrations")
		steerIn.Intent = "steer"
		steerRec, err := b.Send(t.Context(), steerIn)
		require.That(t, err == nil && steerRec.State == driver.Accepted && steerRec.TurnID == rec.TurnID, steerRec, err)

		// ApproveOnce and plain Responder.Answer submit must be rejected without consuming.
		a := keyFor(askEv)
		forged := a
		forged.ApproveOnce = true
		_, err = b.AnswerAction(t.Context(), forged)
		require.That(t, errors.Is(err, driver.ErrAnswerNotWritten), err)

		plain := a
		plain.Answer = &view.QuestionAnswer{Choices: []string{"PostgreSQL"}}
		require.That(t, errors.Is(b.Answer(t.Context(), plain), driver.ErrAnswerNotWritten), "plain Answer must not consume SteerAction")

		// Canceled context must not consume.
		cctx, ccancel := context.WithCancel(t.Context())
		ccancel()
		_, err = b.AnswerAction(cctx, plain)
		require.That(t, errors.Is(err, driver.ErrAnswerNotWritten), err)

		// Oversized custom answer re-prompts with Problem + editable draft.
		tooLong := strings.Repeat("a", 8193)
		oversize := a
		oversize.Answer = &view.QuestionAnswer{Custom: []string{tooLong}}
		act, err := b.AnswerAction(t.Context(), oversize)
		require.That(t, err == nil && act == nil, act, err)
		checkEnded(t, b, askEv)
		askEv = waitKind(t, b, driver.ApprovalRequested)
		require.That(t, askEv.Dialog.Questionnaire != nil && strings.Contains(askEv.Dialog.Questionnaire.Problem, "8192") &&
			askEv.Dialog.Questionnaire.Questions[0].Answer != nil && slices.Equal(askEv.Dialog.Questionnaire.Questions[0].Answer.Custom, []string{tooLong}), askEv.Dialog)

		// Concurrent double submit: exactly one succeeds; Finish(false) allows retry; Finish(true) retires once.
		a = keyFor(askEv)
		a.Answer = &view.QuestionAnswer{Custom: []string{"DuckDB"}}
		type res struct {
			act *driver.SteerAction
			err error
		}
		ch := make(chan res, 2)
		for range 2 {
			go func() {
				act, err := b.AnswerAction(t.Context(), a)
				ch <- res{act, err}
			}()
		}
		r1, r2 := <-ch, <-ch
		if r1.err != nil {
			r1, r2 = r2, r1
		}
		require.That(t, r1.err == nil && r1.act != nil && errors.Is(r2.err, driver.ErrNotFound), r1, r2)
		require.That(t, r1.act.TurnID == rec.TurnID && r1.act.Text == "> Which database?\n\nDuckDB", r1.act)

		// Release without consuming -> retry with a choice succeeds.
		r1.act.Finish(false)
		a.Answer = &view.QuestionAnswer{Choices: []string{"PostgreSQL"}}
		act, err = b.AnswerAction(t.Context(), a)
		require.That(t, err == nil && act != nil && act.Text == "> Which database?\n\nPostgreSQL", act, err)
		act.Finish(true)
		checkEnded(t, b, askEv)

		// Re-submitting after Finish(true) returns ErrNotFound.
		_, err = b.AnswerAction(t.Context(), a)
		require.That(t, errors.Is(err, driver.ErrNotFound), err)
		require.NoError(t, b.Stop(t.Context()))
		waitKind(t, b, driver.TurnEnded)
		require.That(t, r.count(t, "turn/steer") == 1, "only explicit steer should have run")
	})

	t.Run("multi-question review edit and free-text formatting", func(t *testing.T) {
		_, b := openConfigured(t, `{
			"holdTurn": true,
			"asyncQuestions": [
				{"title": "Which database?", "options": ["PostgreSQL", "SQLite"]},
				{"title": "Any deployment constraints?\nInclude region if relevant.", "options": null}
			]
		}`)
		rec, err := b.Send(t.Context(), input("start"))
		require.That(t, err == nil && rec.State == driver.Accepted, rec, err)

		ev0 := waitKind(t, b, driver.ApprovalRequested)
		require.That(t, ev0.Dialog.Questionnaire != nil && len(ev0.Dialog.Questionnaire.Questions) == 2 && ev0.Dialog.Questionnaire.Active == 0, ev0.Dialog)

		a0 := keyFor(ev0)
		a0.Answer = &view.QuestionAnswer{Choices: []string{"SQLite"}}
		act, err := b.AnswerAction(t.Context(), a0)
		require.That(t, err == nil && act == nil, act, err)
		checkEnded(t, b, ev0)

		ev1 := waitKind(t, b, driver.ApprovalRequested)
		require.That(t, ev1.Dialog.Questionnaire.Active == 1 && len(ev1.Dialog.Questionnaire.Questions[1].Options) == 0, ev1.Dialog)
		a1 := keyFor(ev1)
		a1.Answer = &view.QuestionAnswer{Custom: []string{"ap-northeast-1 only"}}
		act, err = b.AnswerAction(t.Context(), a1)
		require.That(t, err == nil && act == nil, act, err)
		checkEnded(t, b, ev1)

		evRev := waitKind(t, b, driver.ApprovalRequested)
		require.That(t, evRev.Dialog.Internal && evRev.Dialog.Questionnaire.Active == 2 && evRev.Dialog.Questionnaire.Submit == questionnaire.ConfirmAnswers, evRev.Dialog)

		// Jump back to Q0 and change SQLite -> PostgreSQL.
		aEdit := keyFor(evRev)
		aEdit.Page = new(0)
		act, err = b.AnswerAction(t.Context(), aEdit)
		require.That(t, err == nil && act == nil, act, err)
		checkEnded(t, b, evRev)

		ev0Edit := waitKind(t, b, driver.ApprovalRequested)
		a0Edit := keyFor(ev0Edit)
		a0Edit.Answer = &view.QuestionAnswer{Choices: []string{"PostgreSQL"}}
		act, err = b.AnswerAction(t.Context(), a0Edit)
		require.That(t, err == nil && act == nil, act, err)
		checkEnded(t, b, ev0Edit)

		evRev2 := waitKind(t, b, driver.ApprovalRequested)
		require.That(t, evRev2.Dialog.Questionnaire.Active == 2, evRev2.Dialog)
		aConfirm := keyFor(evRev2)
		aConfirm.Value = new(questionnaire.ConfirmAnswers)
		act, err = b.AnswerAction(t.Context(), aConfirm)
		require.That(t, err == nil && act != nil && act.TurnID == rec.TurnID, act, err)
		want := "> 1. Which database?\n\nPostgreSQL\n\n> 2. Any deployment constraints?\n> Include region if relevant.\n\nap-northeast-1 only"
		require.That(t, act.Text == want, act.Text)
		act.Finish(true)
		checkEnded(t, b, evRev2)
		require.NoError(t, b.Stop(t.Context()))
		waitKind(t, b, driver.TurnEnded)
	})

	t.Run("cancel closes dialog without interrupting turn", func(t *testing.T) {
		r, b := openConfigured(t, `{
			"holdTurn": true,
			"asyncQuestions": [{"title": "Need tests?", "options": ["Yes", "No"]}]
		}`)
		rec, err := b.Send(t.Context(), input("start"))
		require.That(t, err == nil && rec.State == driver.Accepted, rec, err)
		ev := waitKind(t, b, driver.ApprovalRequested)

		a := keyFor(ev)
		a.Cancelled = true
		act, err := b.AnswerAction(t.Context(), a)
		require.That(t, err == nil && act == nil, act, err)
		checkEnded(t, b, ev)

		// Turn is still active (ConfirmIdle is false) and no interrupt/steer happened.
		idle, err := b.ConfirmIdle(t.Context())
		require.That(t, err == nil && !idle, idle, err)
		require.That(t, r.count(t, "turn/interrupt") == 0 && r.count(t, "turn/steer") == 0)

		require.NoError(t, b.Stop(t.Context()))
		waitKind(t, b, driver.TurnEnded)
	})

	t.Run("turn completion withdraws open async dialog and blocks stale submission", func(t *testing.T) {
		r, b := openConfigured(t, `{
			"asyncQuestions": [{"title": "Which database?", "options": ["PostgreSQL", "SQLite"]}]
		}`)
		rec, err := b.Send(t.Context(), input("quick"))
		require.That(t, err == nil && rec.State == driver.Accepted, rec, err)

		var askEv, endEv, turnEv driver.Event
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		for turnEv.Kind == "" {
			select {
			case ev, ok := <-b.Events():
				require.That(t, ok, "stream ended before TurnEnded")
				switch ev.Kind {
				case driver.ApprovalRequested:
					askEv = ev
				case driver.ApprovalEnded:
					endEv = ev
				case driver.TurnEnded:
					turnEv = ev
				}
			case <-ctx.Done():
				t.Fatal("timeout waiting for turn completion")
			}
		}
		require.That(t, askEv.Dialog != nil && endEv.Dialog != nil && keyFor(endEv) == keyFor(askEv) && endEv.Seq < turnEv.Seq, askEv, endEv, turnEv)

		a := keyFor(askEv)
		a.Answer = &view.QuestionAnswer{Choices: []string{"PostgreSQL"}}
		_, err = b.AnswerAction(t.Context(), a)
		require.That(t, errors.Is(err, driver.ErrNotFound), err)

		idle, err := b.ConfirmIdle(t.Context())
		require.That(t, err == nil && idle, idle, err)

		// Reopening/resuming history with stored async questions must NOT re-open the dialog.
		key := b.Source().Key
		require.NoError(t, b.Close())
		hist, err := r.d.ReadHistory(t.Context(), key, driver.Span{})
		require.NoError(t, err)
		require.That(t, len(hist.Records) >= 2, hist)

		b2 := r.open(t, &key)
		require.That(t, waitKind(t, b2, driver.IdentityReady).Kind == driver.IdentityReady)
		select {
		case ev := <-b2.Events():
			t.Fatalf("unexpected event on resume: %+v", ev)
		case <-time.After(100 * time.Millisecond):
		}
	})

	t.Run("blocking dialog defers async submit without consuming", func(t *testing.T) {
		_, b := openConfigured(t, `{
			"holdTurn": true,
			"asyncQuestions": [{"title": "Which database?", "options": ["PostgreSQL", "SQLite"]}],
			"requests": ["command"]
		}`)
		rec, err := b.Send(t.Context(), input("both"))
		require.That(t, err == nil && rec.State == driver.Accepted, rec, err)

		var asyncEv, cmdEv driver.Event
		for asyncEv.Dialog == nil || cmdEv.Dialog == nil {
			ev := waitKind(t, b, driver.ApprovalRequested)
			if ev.Dialog.Form {
				asyncEv = ev
			} else {
				cmdEv = ev
			}
		}
		aAsync := keyFor(asyncEv)
		aAsync.Answer = &view.QuestionAnswer{Custom: []string{"DuckDB"}}
		act, err := b.AnswerAction(t.Context(), aAsync)
		require.That(t, errors.Is(err, driver.ErrAnswerNotWritten) && errors.Is(err, driver.ErrBusy), err)
		require.That(t, act != nil && act.Retry != nil && act.Retry.Questionnaire != nil &&
			act.Retry.Questionnaire.Questions[0].Answer != nil &&
			slices.Equal(act.Retry.Questionnaire.Questions[0].Answer.Custom, []string{"DuckDB"}), act)

		// Approve blocking command; async form remains intact and submittable afterward (can edit draft too).
		aCmd := keyFor(cmdEv)
		aCmd.Confirmed = new(true)
		require.NoError(t, b.Answer(t.Context(), aCmd))
		checkEnded(t, b, cmdEv)

		aAsync.Answer = &view.QuestionAnswer{Choices: []string{"PostgreSQL"}}
		act, err = b.AnswerAction(t.Context(), aAsync)
		require.That(t, err == nil && act != nil && act.Text == "> Which database?\n\nPostgreSQL", act, err)
		// Calling Finish(true) twice must be idempotent and emit ApprovalEnded only once.
		act.Finish(true)
		act.Finish(true)
		checkEnded(t, b, asyncEv)
		require.NoError(t, b.Stop(t.Context()))
		waitKind(t, b, driver.TurnEnded)
	})

	t.Run("turn steer -32600 invalid request classifies as rejected without poisoning writer", func(t *testing.T) {
		r, b := openConfigured(t, `{"holdTurn": true, "steerRejectCode": -32600}`)
		rec, err := b.Send(t.Context(), input("start"))
		require.That(t, err == nil && rec.State == driver.Accepted, rec, err)

		steer := input("late steer")
		steer.Intent = "steer"
		sRec, err := b.Send(t.Context(), steer)
		require.That(t, err != nil && !errors.Is(err, driver.ErrDeliveryUnknown) && sRec.State == driver.Rejected, sRec, err)

		// Writer must NOT be poisoned: stopping and starting a new turn still works.
		require.NoError(t, b.Stop(t.Context()))
		waitKind(t, b, driver.TurnEnded)
		r.config(t, `{}`)
		nextRec, err := b.Send(t.Context(), input("fresh turn"))
		require.That(t, err == nil && nextRec.State == driver.Accepted, nextRec, err)
		waitKind(t, b, driver.TurnEnded)
	})
}
