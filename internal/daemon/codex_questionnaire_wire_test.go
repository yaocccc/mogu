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

	// Enable global trustAll + directory trust to verify questionnaires are NEVER auto-answered.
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
	require.That(t, d1.ID == d2.ID && !d1.TrustSession && d1.Questionnaire != nil && len(d1.Questionnaire.Questions) == 1 && d1.Questionnaire.Questions[0].NoCustom, d1)
	w.fails(proto.CodeBadRequest, proto.MethodSessionDialog, proto.DialogResponse{
		Session: h, Dialog: d1.ID, BindingEpoch: &d1.BindingEpoch, TrustSession: true,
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
	// The receipt can settle before verified history replaces the preview.
	w.until(h, 3*time.Second, func(s proto.Snapshot) bool {
		return !s.Meta.Busy && e.s.SessionRefreshIdle(h) && slices.ContainsFunc(s.Items, func(it view.Item) bool {
			return it.Role == "tool" && it.ToolName == "custom_srv/lookup" && it.HasResult && !it.Running
		})
	})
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
