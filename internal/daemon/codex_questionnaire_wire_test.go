//go:build linux

package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func readCodexFixtureConfig(t *testing.T, e edgeFixture, method string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(e.cxHome, "fixture-config-"+method+".json"))
	require.NoError(t, err)
	require.That(t, !strings.Contains(string(data), "Bearer ") && !strings.Contains(string(data), "Authorization"), "captured config must not retain MCP credentials")
	var cfg map[string]any
	require.NoError(t, json.Unmarshal(data, &cfg))
	return cfg
}

func TestCodexNativeQuestionnaire(t *testing.T) {
	e := queueEdgeFixture(t)
	w := e.w
	c2 := recoveryPeer(t, e.fixture)
	cfgPath := filepath.Join(e.cxHome, "fixture.json")

	// Enable global Codex trustAll + directory trust to verify questionnaires are NEVER auto-answered.
	writeJSON(t, filepath.Join(e.cfg.StateDir, proto.DaemonConfigFile), map[string]any{
		"trustAll":           true,
		"trustedDirectories": []string{e.cfg.Cwd},
	})

	// 1. Fresh session enables default_mode_request_user_input while retaining Mogu MCP injection.
	writeJSON(t, cfgPath, map[string]any{"captureConfig": true})
	h := e.newEdgeSession(e.cx, "fresh").Session
	w.snapshot(h)
	c2.snapshot(h)
	startCfg := readCodexFixtureConfig(t, e, "start")
	require.That(t, startCfg["has_mcp_servers"] == true && startCfg["features.default_mode_request_user_input"] == true, startCfg)

	// 2. Single-question Default-mode (isBlocking:false) submits directly without Review,
	//    and trustAll MUST NOT auto-answer it.
	writeJSON(t, cfgPath, map[string]any{
		"requests":        []string{"input"},
		"inputBlocking":   false,
		"choiceOptions":   true,
		"expectedAnswers": map[string][]string{"choice": {"two"}},
	})
	e.submit(h, e.cx, "q-single", "ask single", "accepted")
	d1 := w.singleRouteDialog(h, 3*time.Second)
	d2 := c2.singleRouteDialog(h, 3*time.Second)
	require.That(t, d1.ID == d2.ID && d1.TrustDirectory == "" && d1.Questionnaire != nil && len(d1.Questionnaire.Questions) == 1 && d1.Questionnaire.Questions[0].NoCustom, d1)
	w.fails(proto.CodeBadRequest, proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: d1.ID, BindingEpoch: &d1.BindingEpoch, TrustDirectory: true,
	})
	w.fails(proto.CodeBadRequest, proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: d1.ID, BindingEpoch: &d1.BindingEpoch, Answer: &view.QuestionAnswer{Custom: []string{"custom"}},
	})
	ansSingle := proto.DialogResponse{
		Session: h, Dialog: d1.ID, BindingEpoch: &d1.BindingEpoch,
		Answer: &view.QuestionAnswer{Choices: []string{"two"}},
	}
	w.call(proto.MethodSessionDialog, ansSingle, nil)
	c2.fails(proto.CodeNotFound, proto.MethodSessionDialog, ansSingle)
	w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Meta.Dialogs) == 0 })
	require.That(t, e.cxCount(t, "input-accepted") == 1 && e.cxCount(t, "invalid-answer") == 0)

	// 3. Multi-question native requestUserInput with descriptions, isOther, tab edit, and Review.
	writeJSON(t, cfgPath, map[string]any{
		"requests":      []string{"input"},
		"inputBlocking": true,
		"inputQuestions": []map[string]any{
			{
				"id":       "runtime",
				"header":   "Runtime",
				"question": "Pick a runtime",
				"isOther":  false,
				"options": []map[string]string{
					{"label": "Go", "description": "Compiled binary"},
					{"label": "Node", "description": "JavaScript runtime"},
				},
			},
			{
				"id":       "framework",
				"header":   "Framework",
				"question": "Which HTTP router?",
				"isOther":  true,
				"options": []map[string]string{
					{"label": "stdlib", "description": "net/http mux"},
				},
			},
		},
		"expectedAnswers": map[string][]string{
			"runtime":   {"Go"},
			"framework": {"chi"},
		},
	})
	e.submit(h, e.cx, "q-multi", "ask multi", "accepted")
	dm0 := w.singleRouteDialog(h, 3*time.Second)
	require.That(t, dm0.Questionnaire != nil && len(dm0.Questionnaire.Questions) == 2 && dm0.Questionnaire.Active == 0, dm0)
	require.That(t, slices.Equal(dm0.Questionnaire.Questions[0].OptionDescriptions, []string{"Compiled binary", "JavaScript runtime"}), dm0.Questionnaire.Questions[0])
	w.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dm0.ID, BindingEpoch: &dm0.BindingEpoch,
		Answer: &view.QuestionAnswer{Choices: []string{"Node"}},
	}, nil)
	dm1 := w.singleRouteDialog(h, 3*time.Second)
	require.That(t, dm1.Questionnaire.Active == 1 && !dm1.Questionnaire.Questions[1].NoCustom, dm1)
	w.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dm1.ID, BindingEpoch: &dm1.BindingEpoch,
		Answer: &view.QuestionAnswer{Custom: []string{"chi"}},
	}, nil)
	// Edit Q0 from Node -> Go on Review, then submit.
	rev := reviewQuestion(t, w, h, "Node", "chi")
	rev.Value, rev.Page = nil, new(0)
	w.call(proto.MethodSessionDialog, rev, nil)
	dmEdit := w.singleRouteDialog(h, 3*time.Second)
	require.That(t, dmEdit.Questionnaire.Active == 0, dmEdit)
	w.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dmEdit.ID, BindingEpoch: &dmEdit.BindingEpoch,
		Answer: &view.QuestionAnswer{Choices: []string{"Go"}},
	}, nil)
	revFinal := reviewQuestion(t, w, h, "Go", "chi")
	w.call(proto.MethodSessionDialog, revFinal, nil)
	w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Meta.Dialogs) == 0 })
	require.That(t, e.cxCount(t, "input-accepted") == 2 && e.cxCount(t, "invalid-answer") == 0)

	// 4. Oversized (>8192B) single-question answer re-prompts with Problem + editable draft, then accepts shortened reply.
	writeJSON(t, cfgPath, map[string]any{
		"requests":        []string{"input"},
		"inputBlocking":   false,
		"expectedAnswers": map[string][]string{"choice": {"short reply"}},
	})
	e.submit(h, e.cx, "q-oversize", "ask oversize", "accepted")
	dOv := w.singleRouteDialog(h, 3*time.Second)
	tooLong := strings.Repeat("z", 8193)
	w.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dOv.ID, BindingEpoch: &dOv.BindingEpoch,
		Answer: &view.QuestionAnswer{Custom: []string{tooLong}},
	}, nil)
	dRetry := w.singleRouteDialog(h, 3*time.Second)
	require.That(t, dRetry.ID != dOv.ID && dRetry.Questionnaire != nil && strings.Contains(dRetry.Questionnaire.Problem, "8192"), dRetry)
	require.That(t, dRetry.Prefill == tooLong && dRetry.Questionnaire.Questions[0].Answer != nil && slices.Equal(dRetry.Questionnaire.Questions[0].Answer.Custom, []string{tooLong}), dRetry.Questionnaire)
	w.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dRetry.ID, BindingEpoch: &dRetry.BindingEpoch,
		Answer: &view.QuestionAnswer{Custom: []string{"short reply"}},
	}, nil)
	w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Meta.Dialogs) == 0 })
	require.That(t, e.cxCount(t, "input-accepted") == 3 && e.cxCount(t, "invalid-answer") == 0)

	// 5. User cancel sends empty answers; abort clears pending multi-question dialog.
	writeJSON(t, cfgPath, map[string]any{
		"requests":      []string{"input"},
		"inputBlocking": true,
		"choiceOptions": true,
	})
	e.submit(h, e.cx, "q-cancel", "ask cancel", "accepted")
	dCan := w.singleRouteDialog(h, 3*time.Second)
	w.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dCan.ID, BindingEpoch: &dCan.BindingEpoch, Cancelled: true,
	}, nil)
	w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Meta.Dialogs) == 0 })
	require.That(t, e.cxCount(t, "input-denied") == 1 && e.cxCount(t, "invalid-answer") == 0)

	e.submit(h, e.cx, "q-abort", "ask abort", "accepted")
	dAb := w.singleRouteDialog(h, 3*time.Second)
	w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h}, nil)
	w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Meta.Dialogs) == 0 })
	w.fails(proto.CodeNotFound, proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dAb.ID, BindingEpoch: &dAb.BindingEpoch, Cancelled: true,
	})

	// 5. User-configured MCP tool display and command approval still work.
	writeJSON(t, cfgPath, map[string]any{"userMCPTool": true, "requests": []string{"command"}})
	e.submitCompleted(t, h, e.cx, "q-usermcp", "run with user mcp")
	snap := w.snapshot(h)
	require.That(t, slices.ContainsFunc(snap.Items, func(it view.Item) bool {
		return it.ToolName == "custom_srv/lookup"
	}), "user-configured MCP tool display lost")
	require.That(t, e.cxCount(t, "command-accepted") == 1, "command approval broken")

	// 6. Disabling request_user_input via backend.setToolDisabled takes effect on resume
	//    while preserving Mogu MCP injection and omitting default_mode_request_user_input.
	w.call(proto.MethodBackendSetToolDisabled, toolChange("cx", "request_user_input", true), nil)
	w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}, nil)
	w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })
	writeJSON(t, cfgPath, map[string]any{"captureConfig": true})
	e.submitCompleted(t, h, e.cx, "q-resumed", "after disable")
	resumeCfg := readCodexFixtureConfig(t, e, "resume")
	_, hasDefaultResume := resumeCfg["features.default_mode_request_user_input"]
	require.That(t, resumeCfg["has_mcp_servers"] == true && !hasDefaultResume && resumeCfg["tools.experimental_request_user_input.enabled"] == false, resumeCfg)
	require.That(t, e.cxCount(t, "unexpected-mcp-config") == 0, "unexpected MCP config sent to Codex")
}

func TestCodexNativeAsyncQuestionnaire(t *testing.T) {
	e := queueEdgeFixture(t)
	w := e.w
	c2 := recoveryPeer(t, e.fixture)
	cfgPath := filepath.Join(e.cxHome, "fixture.json")

	// trustAll + trustedDirectories MUST NEVER auto-answer async questionnaires.
	writeJSON(t, filepath.Join(e.cfg.StateDir, proto.DaemonConfigFile), map[string]any{
		"trustAll":           true,
		"trustedDirectories": []string{e.cfg.Cwd},
	})

	h := e.newEdgeSession(e.cx, "async-fresh").Session
	w.snapshot(h)
	c2.snapshot(h)

	// 1. Plain async notification (send_message_to_user_async) must NOT open a dialog.
	writeJSON(t, cfgPath, map[string]any{
		"asyncMessage": "Background index rebuild finished.",
	})
	e.submitCompleted(t, h, e.cx, "async-note", "check status")
	snap := w.snapshot(h)
	require.That(t, len(snap.Meta.Dialogs) == 0 && slices.ContainsFunc(snap.Items, func(it view.Item) bool {
		return it.Role == "assistant" && strings.Contains(it.Text, "Background index rebuild finished.")
	}), snap)

	// 2. Single-question async questionnaire:
	//    - agent continues running tools while waiting for user answer,
	//    - normal steer still works while dialog is open,
	//    - queued next turn waits behind T1,
	//    - submitting async answer steers T1 via delivery ledger, then queued next turn runs as T2.
	writeJSON(t, cfgPath, map[string]any{
		"holdTurn": true,
		"asyncQuestions": []map[string]any{
			{"title": "Which database?", "options": []string{"PostgreSQL", "SQLite"}},
		},
		"asyncContinueTool": true,
	})
	e.submit(h, e.cx, "async-single-t1", "start migration", "accepted")
	d1 := w.singleRouteDialog(h, 3*time.Second)
	d2 := c2.singleRouteDialog(h, 3*time.Second)
	require.That(t, d1.ID == d2.ID && d1.TrustDirectory == "" && d1.TimeoutMS == 0 && d1.Questionnaire != nil && len(d1.Questionnaire.Questions) == 1 && !d1.Questionnaire.Questions[0].NoCustom, d1)

	// Wait for the agent's non-blocking follow-up tool to finish while the dialog is STILL open.
	w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return len(s.Meta.Dialogs) == 1 && slices.ContainsFunc(s.Items, func(it view.Item) bool {
			return it.Role == "tool" && it.HasResult && it.Text == "still working"
		})
	})

	// Normal steer works while async questionnaire is open.
	var steerOp proto.OperationStatus
	w.call(proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "async-normal-steer", Intent: "steer", RouteID: e.cx, Text: "normal steer while dialog open",
	}, &steerOp)
	require.That(t, steerOp.State == "accepted", steerOp)

	// Queue a next turn M2 while T1 is still active; async answer must steer T1, then M2 runs as T2.
	var queuedOp proto.OperationStatus
	w.call(proto.MethodSessionSubmit, proto.SubmitParams{
		Session: h, OperationID: "async-queued-t2", Intent: "next", RouteID: e.cx, Text: "second turn after T1",
	}, &queuedOp)
	require.That(t, queuedOp.State == "queued", queuedOp)

	// Switch fixture so the async answer steer completes T1, and T2 completes normally without asyncQuestions.
	writeJSON(t, cfgPath, map[string]any{"finishOnSteer": true})
	ansSingle := proto.DialogResponse{
		Session: h, Dialog: d1.ID, BindingEpoch: &d1.BindingEpoch,
		Answer: &view.QuestionAnswer{Choices: []string{"PostgreSQL"}},
	}
	w.call(proto.MethodSessionDialog, ansSingle, nil)
	c2.fails(proto.CodeNotFound, proto.MethodSessionDialog, ansSingle)
	e.await(t, "async-single-t1", "completed")
	e.await(t, "async-queued-t2", "completed")
	snap = w.until(h, 5*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && len(s.Meta.Dialogs) == 0 && slices.ContainsFunc(s.Items, func(it view.Item) bool {
			return it.Role == "user" && it.Text == "> Which database?\n\nPostgreSQL"
		}) && slices.ContainsFunc(s.Items, func(it view.Item) bool {
			return it.Role == "user" && it.Text == "second turn after T1"
		})
	})
	idxAns := slices.IndexFunc(snap.Items, func(it view.Item) bool { return it.Role == "user" && it.Text == "> Which database?\n\nPostgreSQL" })
	idxT2 := slices.IndexFunc(snap.Items, func(it view.Item) bool { return it.Role == "user" && it.Text == "second turn after T1" })
	require.That(t, idxAns >= 0 && idxT2 > idxAns, "async answer must precede T2", idxAns, idxT2)
	require.That(t, e.cxCount(t, "turn/steer") == 2, "expected 1 normal steer + 1 async answer steer")

	// 3. Multi-question async questionnaire: choices + free-text, edit on Review, submit via steer.
	writeJSON(t, cfgPath, map[string]any{
		"holdTurn": true,
		"asyncQuestions": []map[string]any{
			{"title": "Target runtime?", "options": []string{"Go", "Rust"}},
			{"title": "Any notes?", "options": nil},
		},
	})
	e.submit(h, e.cx, "async-multi", "start multi", "accepted")
	dm0 := w.singleRouteDialog(h, 3*time.Second)
	require.That(t, dm0.Questionnaire != nil && len(dm0.Questionnaire.Questions) == 2 && dm0.Questionnaire.Active == 0, dm0)
	w.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dm0.ID, BindingEpoch: &dm0.BindingEpoch,
		Answer: &view.QuestionAnswer{Choices: []string{"Rust"}},
	}, nil)
	dm1 := w.singleRouteDialog(h, 3*time.Second)
	require.That(t, dm1.Questionnaire.Active == 1 && len(dm1.Questionnaire.Questions[1].Options) == 0, dm1)
	w.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dm1.ID, BindingEpoch: &dm1.BindingEpoch,
		Answer: &view.QuestionAnswer{Custom: []string{"keep binary small"}},
	}, nil)
	rev := reviewQuestion(t, w, h, "Rust", "keep binary small")
	rev.Value, rev.Page = nil, new(0)
	w.call(proto.MethodSessionDialog, rev, nil)
	dm0Edit := w.singleRouteDialog(h, 3*time.Second)
	w.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dm0Edit.ID, BindingEpoch: &dm0Edit.BindingEpoch,
		Answer: &view.QuestionAnswer{Choices: []string{"Go"}},
	}, nil)
	writeJSON(t, cfgPath, map[string]any{"finishOnSteer": true})
	revFinal := reviewQuestion(t, w, h, "Go", "keep binary small")
	w.call(proto.MethodSessionDialog, revFinal, nil)
	e.await(t, "async-multi", "completed")
	wantMulti := "> 1. Target runtime?\n\nGo\n\n> 2. Any notes?\n\nkeep binary small"
	w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && len(s.Meta.Dialogs) == 0 && slices.ContainsFunc(s.Items, func(it view.Item) bool {
			return it.Role == "user" && it.Text == wantMulti
		})
	})
	require.That(t, e.cxCount(t, "turn/steer") == 3)

	// 4. User cancel closes async questionnaire WITHOUT interrupting the turn or sending turn/steer.
	writeJSON(t, cfgPath, map[string]any{
		"holdTurn": true,
		"asyncQuestions": []map[string]any{
			{"title": "Proceed anyway?", "options": []string{"Yes", "No"}},
		},
	})
	e.submit(h, e.cx, "async-cancel", "start cancel", "accepted")
	dCan := w.singleRouteDialog(h, 3*time.Second)
	w.call(proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dCan.ID, BindingEpoch: &dCan.BindingEpoch, Cancelled: true,
	}, nil)
	w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Busy && len(s.Meta.Dialogs) == 0 })
	require.That(t, e.cxCount(t, "turn/steer") == 3 && e.cxCount(t, "turn/interrupt") == 0)
	w.call(proto.MethodSessionAbort, proto.SessionRef{Session: h}, nil)
	e.await(t, "async-cancel", "failed")
	w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Meta.Dialogs) == 0 })

	// 5. Turn completes before user submits -> dialog withdrawn, no new turn started, resume does not re-open.
	writeJSON(t, cfgPath, map[string]any{
		"asyncQuestions": []map[string]any{
			{"title": "Late question?", "options": []string{"A", "B"}},
		},
	})
	e.submitCompleted(t, h, e.cx, "async-late-end", "finish quickly")
	w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return !s.Meta.Busy && len(s.Meta.Dialogs) == 0 })
	require.That(t, e.cxCount(t, "turn/steer") == 3)

	// Closing and resuming the session with stored async questions must NOT re-open any dialog.
	w.call(proto.MethodSessionClose, proto.SessionCloseParams{Session: h}, nil)
	w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return s.Meta.Phase == proto.PhaseCold })
	writeJSON(t, cfgPath, map[string]any{})
	e.submitCompleted(t, h, e.cx, "async-after-resume", "new turn after resume")
	snapAfterResume := w.snapshot(h)
	require.That(t, len(snapAfterResume.Meta.Dialogs) == 0, snapAfterResume.Meta.Dialogs)

	// 6. Unknown delivery on async steer persists in the delivery ledger (no silent bypass).
	writeJSON(t, cfgPath, map[string]any{
		"holdTurn": true,
		"asyncQuestions": []map[string]any{
			{"title": "Confirm deploy?", "options": []string{"Ship", "Hold"}},
		},
	})
	e.submit(h, e.cx, "async-unknown-turn", "deploy", "accepted")
	dUnk := w.singleRouteDialog(h, 3*time.Second)
	writeJSON(t, cfgPath, map[string]any{"lostSteerAck": true})
	w.fails(proto.CodeUnknown, proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: dUnk.ID, BindingEpoch: &dUnk.BindingEpoch,
		Answer: &view.QuestionAnswer{Choices: []string{"Ship"}},
	})
	snapUnk := w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.SwitchState == "unknown" && slices.ContainsFunc(s.Meta.PendingOperations, func(op proto.OperationStatus) bool {
			return strings.HasPrefix(op.OperationID, "dialog:") && op.State == "unknown" && op.Intent == "steer"
		})
	})
	require.That(t, len(snapUnk.Meta.Dialogs) == 0, snapUnk.Meta)
}

func TestCodexAsyncQuestionnaireReviewRegressions(t *testing.T) {
	t.Run("P1-1 scenario A model catalog unavailable retains dialog and draft for fresh-op retry", func(t *testing.T) {
		e := queueEdgeFixture(t)
		w := e.w
		cfgPath := filepath.Join(e.cxHome, "fixture.json")
		h := e.newEdgeSession(e.cx, "p1a-fresh").Session
		w.snapshot(h)

		writeJSON(t, cfgPath, map[string]any{
			"holdTurn": true,
			"asyncQuestions": []map[string]any{
				{"title": "Which database?", "options": []string{"PostgreSQL", "SQLite"}},
			},
		})
		e.submit(h, e.cx, "p1a-t1", "start", "accepted")
		d1 := w.singleRouteDialog(h, 3*time.Second)

		// Make model/list temporarily unavailable during async answer dispatch.
		writeJSON(t, cfgPath, map[string]any{
			"holdTurn":    true,
			"unavailable": []string{"model/list"},
		})
		resp1 := proto.DialogResponse{
			Session: h, Dialog: d1.ID, BindingEpoch: &d1.BindingEpoch,
			Answer: &view.QuestionAnswer{Custom: []string{"DuckDB"}},
		}
		err1 := w.wait(w.send(proto.MethodSessionDialog, resp1), nil)
		require.That(t, err1 != nil && err1.Code == proto.CodeUnavailable && err1.Reason == "model_catalog_unavailable", err1)
		require.That(t, e.cxCount(t, "turn/steer") == 0 && e.cxCount(t, "turn/start") == 1, "no native steer should have been written")

		// Dialog must re-appear with a fresh public ID and preserved custom draft; old ID rejected.
		dRetry := w.singleRouteDialog(h, 3*time.Second)
		require.That(t, dRetry.ID != d1.ID, "retry must mint a fresh public dialog ID")
		require.That(t, dRetry.Questionnaire != nil && len(dRetry.Questionnaire.Questions) == 1 &&
			dRetry.Questionnaire.Questions[0].Answer != nil &&
			slices.Equal(dRetry.Questionnaire.Questions[0].Answer.Custom, []string{"DuckDB"}), dRetry)
		w.fails(proto.CodeNotFound, proto.MethodSessionDialog, resp1)

		// Recover model/list and explicitly retry with the new dialog ID -> succeeds once.
		writeJSON(t, cfgPath, map[string]any{"finishOnSteer": true})
		w.call(proto.MethodSessionDialog, proto.DialogResponse{
			Session: h, Dialog: dRetry.ID, BindingEpoch: &dRetry.BindingEpoch,
			Answer: &view.QuestionAnswer{Custom: []string{"DuckDB"}},
		}, nil)
		e.await(t, "p1a-t1", "completed")
		require.That(t, e.cxCount(t, "turn/steer") == 1 && e.cxCount(t, "turn/start") == 1)
		snap := w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
			return !s.Meta.Busy && len(s.Meta.Dialogs) == 0 && slices.ContainsFunc(s.Items, func(it view.Item) bool {
				return it.Role == "user" && it.Text == "> Which database?\n\nDuckDB"
			})
		})
		require.That(t, len(snap.Meta.Dialogs) == 0)
	})

	t.Run("P1-1 scenario B blocking approval during preflight preserves dialog draft and queued next safety", func(t *testing.T) {
		e := queueEdgeFixture(t)
		w := e.w
		cfgPath := filepath.Join(e.cxHome, "fixture.json")
		h := e.newEdgeSession(e.cx, "p1b-fresh").Session
		w.snapshot(h)

		writeJSON(t, cfgPath, map[string]any{
			"holdTurn": true,
			"asyncQuestions": []map[string]any{
				{"title": "Which database?", "options": []string{"PostgreSQL", "SQLite"}},
			},
		})
		e.submit(h, e.cx, "p1b-t1", "start", "accepted")
		d1 := w.singleRouteDialog(h, 3*time.Second)

		// Queue a next turn M2 behind T1.
		var qOp proto.OperationStatus
		w.call(proto.MethodSessionSubmit, proto.SubmitParams{
			Session: h, OperationID: "p1b-m2", Intent: "next", RouteID: e.cx, Text: "queued next turn",
		}, &qOp)
		require.That(t, qOp.State == "queued", qOp)

		// Inject a blocking command approval during model/list preflight.
		writeJSON(t, cfgPath, map[string]any{
			"holdTurn":       true,
			"askOnModelList": []string{"command"},
		})
		resp1 := proto.DialogResponse{
			Session: h, Dialog: d1.ID, BindingEpoch: &d1.BindingEpoch,
			Answer: &view.QuestionAnswer{Custom: []string{"ClickHouse"}},
		}
		err1 := w.wait(w.send(proto.MethodSessionDialog, resp1), nil)
		require.That(t, err1 != nil && err1.Code == proto.CodeUnavailable && err1.Reason == "not_accepted", err1)
		require.That(t, e.cxCount(t, "turn/steer") == 0 && e.cxCount(t, "turn/start") == 1)

		// Both the blocking command approval AND the retried async questionnaire must be visible,
		// with a new public dialog ID, preserved draft, and queued M2 safely paused.
		snap := w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
			return len(s.Meta.Dialogs) == 2 && s.Meta.QueuePaused
		})
		var cmdDlg, asyncRetry proto.Dialog
		for _, d := range snap.Meta.Dialogs {
			if d.Questionnaire != nil {
				asyncRetry = d
			} else {
				cmdDlg = d
			}
		}
		require.That(t, cmdDlg.ID != "" && asyncRetry.ID != "" && asyncRetry.ID != d1.ID, snap.Meta.Dialogs)
		require.That(t, asyncRetry.Questionnaire.Questions[0].Answer != nil &&
			slices.Equal(asyncRetry.Questionnaire.Questions[0].Answer.Custom, []string{"ClickHouse"}), asyncRetry)
		w.fails(proto.CodeNotFound, proto.MethodSessionDialog, resp1)

		// Approve the blocking command; turn stays active (holdTurn: true) so async questionnaire remains open and submittable.
		writeJSON(t, cfgPath, map[string]any{"holdTurn": true, "finishOnSteer": true})
		w.call(proto.MethodSessionDialog, proto.DialogResponse{
			Session: h, Dialog: cmdDlg.ID, BindingEpoch: &cmdDlg.BindingEpoch, Confirmed: new(true),
		}, nil)
		w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
			return len(s.Meta.Dialogs) == 1 && s.Meta.Dialogs[0].ID == asyncRetry.ID
		})

		// User explicitly retries with the new ID -> succeeds into T1; M2 remains paused until explicit resume.
		w.call(proto.MethodSessionDialog, proto.DialogResponse{
			Session: h, Dialog: asyncRetry.ID, BindingEpoch: &asyncRetry.BindingEpoch,
			Answer: &view.QuestionAnswer{Custom: []string{"ClickHouse"}},
		}, nil)
		e.await(t, "p1b-t1", "completed")
		require.That(t, e.cxCount(t, "turn/steer") == 1 && e.cxCount(t, "turn/start") == 1)
		snapPaused := w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
			return !s.Meta.Busy && len(s.Meta.Dialogs) == 0 && s.Meta.QueuePaused && len(s.Meta.QueuedPreviews) == 1
		})
		require.That(t, snapPaused.Meta.QueuedPreviews["p1b-m2"].Text == "queued next turn", snapPaused.Meta.QueuedPreviews)

		// Explicitly resume queue -> M2 runs once as T2 after T1's steer answer.
		writeJSON(t, cfgPath, map[string]any{})
		w.call(proto.MethodSessionResumePending, proto.SessionRef{Session: h}, nil)
		e.await(t, "p1b-m2", "completed")
		require.That(t, e.cxCount(t, "turn/steer") == 1 && e.cxCount(t, "turn/start") == 2)
		snapDone := w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
			return !s.Meta.Busy && !s.Meta.QueuePaused && slices.ContainsFunc(s.Items, func(it view.Item) bool {
				return it.Role == "user" && it.Text == "queued next turn"
			})
		})
		idxAns := slices.IndexFunc(snapDone.Items, func(it view.Item) bool { return it.Role == "user" && it.Text == "> Which database?\n\nClickHouse" })
		idxM2 := slices.IndexFunc(snapDone.Items, func(it view.Item) bool { return it.Role == "user" && it.Text == "queued next turn" })
		require.That(t, idxAns >= 0 && idxM2 > idxAns, idxAns, idxM2)
	})

	t.Run("P2-1 delayed failing abort keeps async questionnaire for manual retry", func(t *testing.T) {
		e := queueEdgeFixture(t)
		w := e.w
		c2 := recoveryPeer(t, e.fixture)
		cfgPath := filepath.Join(e.cxHome, "fixture.json")
		h := e.newEdgeSession(e.cx, "p21-fresh").Session
		w.snapshot(h)
		c2.snapshot(h)

		writeJSON(t, cfgPath, map[string]any{
			"holdTurn":      true,
			"holdInterrupt": true,
			"failInterrupt": true,
			"asyncQuestions": []map[string]any{
				{"title": "Target env?", "options": []string{"staging", "prod"}},
			},
		})
		e.submit(h, e.cx, "p21-t1", "deploy", "accepted")
		d1 := w.singleRouteDialog(h, 3*time.Second)

		// Client A initiates session.abort whose native turn/interrupt is held.
		abortReq := w.send(proto.MethodSessionAbort, proto.SessionRef{Session: h})
		waitFor(t, 3*time.Second, "turn/interrupt arrived", func() bool {
			return e.cxCount(t, "turn/interrupt") == 1
		})

		// While stopping fence is active, Client B submits the async questionnaire.
		resp1 := proto.DialogResponse{
			Session: h, Dialog: d1.ID, BindingEpoch: &d1.BindingEpoch,
			Answer: &view.QuestionAnswer{Custom: []string{"canary"}},
		}
		errB := c2.wait(c2.send(proto.MethodSessionDialog, resp1), nil)
		require.That(t, errB != nil && errB.Code == proto.CodeUnavailable && errB.Reason == "answer_not_written", errB)
		require.That(t, e.cxCount(t, "turn/steer") == 0)

		// Release held turn/interrupt so it fails; T1 remains active and dialog is retriable with draft preserved.
		require.NoError(t, os.WriteFile(filepath.Join(e.cxHome, "release-interrupt"), []byte("go"), 0o600))
		abortErr := w.wait(abortReq, nil)
		require.That(t, abortErr != nil, "expected failed abort")

		dRetry := c2.singleRouteDialog(h, 3*time.Second)
		require.That(t, dRetry.ID != d1.ID, dRetry)
		require.That(t, dRetry.Questionnaire != nil && dRetry.Questionnaire.Questions[0].Answer != nil &&
			slices.Equal(dRetry.Questionnaire.Questions[0].Answer.Custom, []string{"canary"}), dRetry)
		c2.fails(proto.CodeNotFound, proto.MethodSessionDialog, resp1)

		snapBusy := w.snapshot(h)
		require.That(t, snapBusy.Meta.Busy && e.cxCount(t, "turn/steer") == 0, snapBusy.Meta)

		// Retry after failed abort clears stopping fence -> succeeds into T1 once.
		writeJSON(t, cfgPath, map[string]any{"finishOnSteer": true})
		c2.call(proto.MethodSessionDialog, proto.DialogResponse{
			Session: h, Dialog: dRetry.ID, BindingEpoch: &dRetry.BindingEpoch,
			Answer: &view.QuestionAnswer{Custom: []string{"canary"}},
		}, nil)
		e.await(t, "p21-t1", "completed")
		require.That(t, e.cxCount(t, "turn/steer") == 1 && e.cxCount(t, "turn/start") == 1)
	})

	for _, tc := range []struct {
		status    string
		wantOpSt  string
		wantError string
	}{
		{"completed", "completed", ""},
		{"failed", "failed", "turn_failed"},
		{"interrupted", "failed", "interrupted"},
	} {
		t.Run("P2-2 turn "+tc.status+" before steer ACK reports dialog accepted", func(t *testing.T) {
			e := queueEdgeFixture(t)
			w := e.w
			cfgPath := filepath.Join(e.cxHome, "fixture.json")
			h := e.newEdgeSession(e.cx, "p22-"+tc.status).Session
			w.snapshot(h)

			writeJSON(t, cfgPath, map[string]any{
				"holdTurn": true,
				"asyncQuestions": []map[string]any{
					{"title": "Proceed?", "options": []string{"Yes", "No"}},
				},
			})
			e.submit(h, e.cx, "p22-t1", "run", "accepted")
			d1 := w.singleRouteDialog(h, 3*time.Second)

			writeJSON(t, cfgPath, map[string]any{
				"completeBeforeSteerAck":       true,
				"completeBeforeSteerAckStatus": tc.status,
				"holdSteerAck":                 true,
			})
			dlgReq := w.send(proto.MethodSessionDialog, proto.DialogResponse{
				Session: h, Dialog: d1.ID, BindingEpoch: &d1.BindingEpoch,
				Answer: &view.QuestionAnswer{Choices: []string{"Yes"}},
			})
			// Wait until native turn/completed settles T1 BEFORE releasing steer ACK.
			e.await(t, "p22-t1", tc.wantOpSt)
			require.That(t, e.cxCount(t, "turn/steer") == 1)

			require.NoError(t, os.WriteFile(filepath.Join(e.cxHome, "release-steer-ack"), []byte("go"), 0o600))
			dlgErr := w.wait(dlgReq, nil)
			require.That(t, dlgErr == nil, "natively accepted steer before "+tc.status+" must return nil, got", dlgErr)
			require.That(t, e.cxCount(t, "turn/steer") == 1 && e.cxCount(t, "turn/start") == 1)

			snap := w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
				return !s.Meta.Busy && len(s.Meta.Dialogs) == 0
			})
			require.That(t, len(snap.Meta.Dialogs) == 0 && snap.Meta.SwitchState != "unknown", snap.Meta)
		})
	}

	t.Run("P2-3 single-question free-text and no-options drafts survive busy retry without auto-submit", func(t *testing.T) {
		e := queueEdgeFixture(t)
		w := e.w
		cfgPath := filepath.Join(e.cxHome, "fixture.json")
		h := e.newEdgeSession(e.cx, "p23-fresh").Session
		w.snapshot(h)

		// Part A: Single question with options + blocking approval -> custom text preserved & editable.
		writeJSON(t, cfgPath, map[string]any{
			"holdTurn": true,
			"asyncQuestions": []map[string]any{
				{"title": "Which database?", "options": []string{"PostgreSQL", "SQLite"}},
			},
			"requests": []string{"command"},
		})
		e.submit(h, e.cx, "p23-t1", "start", "accepted")
		snap := w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 2 })
		var cmdDlg, asyncDlg proto.Dialog
		for _, d := range snap.Meta.Dialogs {
			if d.Questionnaire != nil {
				asyncDlg = d
			} else {
				cmdDlg = d
			}
		}
		respBusy := proto.DialogResponse{
			Session: h, Dialog: asyncDlg.ID, BindingEpoch: &asyncDlg.BindingEpoch,
			Answer: &view.QuestionAnswer{Custom: []string{"initial custom draft"}},
		}
		errBusy := w.wait(w.send(proto.MethodSessionDialog, respBusy), nil)
		require.That(t, errBusy != nil && errBusy.Code == proto.CodeUnavailable && errBusy.Reason == "answer_not_written", errBusy)
		require.That(t, e.cxCount(t, "turn/steer") == 0)

		snapRetry := w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 2 })
		var asyncRetry proto.Dialog
		for _, d := range snapRetry.Meta.Dialogs {
			if d.Questionnaire != nil {
				asyncRetry = d
			}
		}
		require.That(t, asyncRetry.ID != "" && asyncRetry.ID != asyncDlg.ID, asyncRetry)
		require.That(t, asyncRetry.Questionnaire.Questions[0].Answer != nil &&
			slices.Equal(asyncRetry.Questionnaire.Questions[0].Answer.Custom, []string{"initial custom draft"}), asyncRetry)
		w.fails(proto.CodeNotFound, proto.MethodSessionDialog, respBusy)

		// Approving blocking command must NOT auto-submit the saved draft.
		writeJSON(t, cfgPath, map[string]any{"holdTurn": true, "finishOnSteer": true})
		w.call(proto.MethodSessionDialog, proto.DialogResponse{
			Session: h, Dialog: cmdDlg.ID, BindingEpoch: &cmdDlg.BindingEpoch, Confirmed: new(true),
		}, nil)
		w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
			return len(s.Meta.Dialogs) == 1 && s.Meta.Dialogs[0].ID == asyncRetry.ID
		})
		require.That(t, e.cxCount(t, "turn/steer") == 0, "draft must not auto-submit after blocking dialog clears")

		// User edits draft and explicitly submits -> succeeds once with edited text.
		w.call(proto.MethodSessionDialog, proto.DialogResponse{
			Session: h, Dialog: asyncRetry.ID, BindingEpoch: &asyncRetry.BindingEpoch,
			Answer: &view.QuestionAnswer{Custom: []string{"edited custom draft"}},
		}, nil)
		e.await(t, "p23-t1", "completed")
		require.That(t, e.cxCount(t, "turn/steer") == 1)
		w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
			return !s.Meta.Busy && slices.ContainsFunc(s.Items, func(it view.Item) bool {
				return it.Role == "user" && it.Text == "> Which database?\n\nedited custom draft"
			})
		})

		// Part B: Single free-text-only question (options: null) -> both Questionnaire.Answer and Prefill preserved.
		writeJSON(t, cfgPath, map[string]any{
			"holdTurn": true,
			"asyncQuestions": []map[string]any{
				{"title": "Any constraints?", "options": nil},
			},
			"requests": []string{"command"},
		})
		e.submit(h, e.cx, "p23-t2", "part b", "accepted")
		snap2 := w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 2 })
		var cmdDlg2, inputDlg proto.Dialog
		for _, d := range snap2.Meta.Dialogs {
			if d.Questionnaire != nil {
				inputDlg = d
			} else {
				cmdDlg2 = d
			}
		}
		errBusy2 := w.wait(w.send(proto.MethodSessionDialog, proto.DialogResponse{
			Session: h, Dialog: inputDlg.ID, BindingEpoch: &inputDlg.BindingEpoch,
			Value: new("keep memory under 128MB"),
		}), nil)
		require.That(t, errBusy2 != nil && errBusy2.Reason == "answer_not_written", errBusy2)

		snap2Retry := w.until(h, 3*time.Second, func(s proto.Snapshot) bool { return len(s.Meta.Dialogs) == 2 })
		var inputRetry proto.Dialog
		for _, d := range snap2Retry.Meta.Dialogs {
			if d.Questionnaire != nil {
				inputRetry = d
			}
		}
		require.That(t, inputRetry.ID != inputDlg.ID && inputRetry.Prefill == "keep memory under 128MB" &&
			inputRetry.Questionnaire.Questions[0].Answer != nil &&
			slices.Equal(inputRetry.Questionnaire.Questions[0].Answer.Custom, []string{"keep memory under 128MB"}), inputRetry)

		writeJSON(t, cfgPath, map[string]any{"holdTurn": true, "finishOnSteer": true})
		w.call(proto.MethodSessionDialog, proto.DialogResponse{
			Session: h, Dialog: cmdDlg2.ID, BindingEpoch: &cmdDlg2.BindingEpoch, Confirmed: new(true),
		}, nil)
		w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
			return len(s.Meta.Dialogs) == 1 && s.Meta.Dialogs[0].ID == inputRetry.ID
		})
		w.call(proto.MethodSessionDialog, proto.DialogResponse{
			Session: h, Dialog: inputRetry.ID, BindingEpoch: &inputRetry.BindingEpoch,
			Value: new("keep memory under 128MB"),
		}, nil)
		e.await(t, "p23-t2", "completed")
		require.That(t, e.cxCount(t, "turn/steer") == 2)

		// Part C: Multi-question Review deferred by model/list unavailable preserves Review answers and editability.
		writeJSON(t, cfgPath, map[string]any{
			"holdTurn": true,
			"asyncQuestions": []map[string]any{
				{"title": "Language?", "options": []string{"Go", "Rust"}},
				{"title": "Notes?", "options": nil},
			},
		})
		e.submit(h, e.cx, "p23-t3", "part c", "accepted")
		m0 := w.singleRouteDialog(h, 3*time.Second)
		w.call(proto.MethodSessionDialog, proto.DialogResponse{
			Session: h, Dialog: m0.ID, BindingEpoch: &m0.BindingEpoch,
			Answer: &view.QuestionAnswer{Choices: []string{"Rust"}},
		}, nil)
		m1 := w.singleRouteDialog(h, 3*time.Second)
		w.call(proto.MethodSessionDialog, proto.DialogResponse{
			Session: h, Dialog: m1.ID, BindingEpoch: &m1.BindingEpoch,
			Answer: &view.QuestionAnswer{Custom: []string{"tiny binary"}},
		}, nil)
		rev := reviewQuestion(t, w, h, "Rust", "tiny binary")

		writeJSON(t, cfgPath, map[string]any{"holdTurn": true, "unavailable": []string{"model/list"}})
		errRev := w.wait(w.send(proto.MethodSessionDialog, rev), nil)
		require.That(t, errRev != nil && errRev.Reason == "model_catalog_unavailable", errRev)
		require.That(t, e.cxCount(t, "turn/steer") == 2)

		// Review re-appears with fresh dialog ID and all answers preserved; user can edit Q0 and submit once.
		revRetry := reviewQuestion(t, w, h, "Rust", "tiny binary")
		require.That(t, revRetry.Dialog != rev.Dialog, revRetry)
		w.fails(proto.CodeNotFound, proto.MethodSessionDialog, rev)

		revRetry.Value, revRetry.Page = nil, new(0)
		w.call(proto.MethodSessionDialog, revRetry, nil)
		m0Edit := w.singleRouteDialog(h, 3*time.Second)
		w.call(proto.MethodSessionDialog, proto.DialogResponse{
			Session: h, Dialog: m0Edit.ID, BindingEpoch: &m0Edit.BindingEpoch,
			Answer: &view.QuestionAnswer{Choices: []string{"Go"}},
		}, nil)
		writeJSON(t, cfgPath, map[string]any{"holdTurn": true, "finishOnSteer": true})
		revFinal := reviewQuestion(t, w, h, "Go", "tiny binary")
		w.call(proto.MethodSessionDialog, revFinal, nil)
		e.await(t, "p23-t3", "completed")
		require.That(t, e.cxCount(t, "turn/steer") == 3)
	})
}
