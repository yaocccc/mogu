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
