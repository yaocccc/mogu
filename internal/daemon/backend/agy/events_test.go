package agy

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestStartupArgsAllowlist(t *testing.T) {
	okArgs, err := StartupArgs([]string{"--disable-telemetry", "--sandbox", "--process-per-session", "--agent", "reviewer"})
	require.NoError(t, err)
	require.That(t, strings.Join(okArgs, " ") == "--disable-telemetry --sandbox --process-per-session --agent reviewer", okArgs)

	okEq, err := StartupArgs([]string{"--agent=planner"})
	require.NoError(t, err)
	require.That(t, strings.Join(okEq, " ") == "--agent planner", okEq)

	for _, unsafe := range [][]string{
		{"--dangerously-skip-permissions"},
		{"--login"},
		{"--ide-mcp-port", "9000"},
		{"--log-file", "/tmp/acp.log"},
		{"--add-dir", "/etc"},
		{"--server"},
		{"--no-server"},
		{"--remote-agent"},
		{"--remote-control"},
		{"-p", "prompt"},
		{"--print", "prompt"},
		{"--settings", `{"agentMode":"auto"}`},
		{"--mode", "auto"},
		{"--model", "gemini-4-neon"},
		{"-c"},
		{"--continue"},
		{"--conversation", "abc"},
		{"--agent"},
		{"--agent="},
		{"--agent", "--sandbox"},
		{"--sandbox=true"},
		{"positional"},
		{"--agent=bad\x00nul"},
	} {
		_, err := StartupArgs(unsafe)
		require.Thatf(t, err != nil, "accepted unsafe startup args %v", unsafe)
	}
}

func TestSanitizeTextAndStopReasons(t *testing.T) {
	dirty := "\x1b[31mRed\x1b[0m \x1b]0;WindowTitle\x07text\r\nwith\tcontrols\x00\x08\u200b!"
	clean := SanitizeText(dirty)
	require.Thatf(t, clean == "Red text\nwith\tcontrols!", "unexpected sanitized text: %q", clean)

	cases := []struct {
		reason  string
		outcome driver.TurnOutcome
		tag     string
	}{
		{"end_turn", driver.TurnCompleted, ""},
		{"cancelled", driver.TurnInterrupted, "cancelled"},
		{"refusal", driver.TurnFailed, "refusal"},
		{"max_tokens", driver.TurnFailed, "max_tokens"},
		{"max_turn_requests", driver.TurnFailed, "max_turn_requests"},
		{"future_unknown_reason", driver.NoTurnEvidence, "unknown_stop_reason"},
		{"", driver.NoTurnEvidence, "unknown_stop_reason"},
	}
	for _, tc := range cases {
		got, tag := ClassifyStopReason(tc.reason)
		require.That(t, got == tc.outcome && tag == tc.tag, tc.reason, got, tag)
	}
}

func TestProjectorSeparationDiffIsolationReplayAndEpoch(t *testing.T) {
	src := driver.Source{
		Key:   driver.NativeKey{Kind: Kind, Namespace: "/ns", ID: "sess-42"},
		Epoch: 7,
	}
	p := NewProjector(src, nil)

	// 1. Replay mode must suppress live events completely while recording messages.
	p.SetReplaying(true)
	evs, err := p.HandleUpdate(json.RawMessage(`{"sessionId":"sess-42","update":{"sessionUpdate":"user_message_chunk","messageId":"u1","content":{"type":"text","text":"hello"}}}`))
	require.That(t, err == nil && len(evs) == 0, err, evs)
	evs, err = p.HandleUpdate(json.RawMessage(`{"sessionId":"sess-42","update":{"sessionUpdate":"agent_message_chunk","messageId":"a1","content":{"type":"text","text":"world"}}}`))
	require.That(t, err == nil && len(evs) == 0, err, evs)
	replayed := p.ReplayedRecords()
	require.That(t, len(replayed) == 2 && replayed[0].Role == "user" && replayed[1].Role == "assistant" && replayed[1].Parent == "u1", replayed)
	p.SetReplaying(false)

	// 2. Updates for another sessionId are ignored without advancing or polluting LiveFrame.
	evs, err = p.HandleUpdate(json.RawMessage(`{"sessionId":"other-sess","update":{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"leak"}}}`))
	require.That(t, err == nil && len(evs) == 0, err, evs)

	// 3. Thinking deltas and response text deltas stay strictly separated.
	evs, err = p.HandleUpdate(json.RawMessage(`{"sessionId":"sess-42","update":{"sessionUpdate":"agent_thought_chunk","messageId":"t1","content":{"type":"text","text":"\u001b[33mstep 1\u001b[0m"}}}`))
	require.That(t, err == nil && len(evs) == 1 && evs[0].Source == src && evs[0].Seq == 1, err, evs)
	evs2, err := p.HandleUpdate(json.RawMessage(`{"sessionId":"sess-42","update":{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"final "}}}`))
	require.NoError(t, err)
	evs3, err := p.HandleUpdate(json.RawMessage(`{"sessionId":"sess-42","update":{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"answer"}}}`))
	require.NoError(t, err)
	require.That(t, evs2[0].Seq == 2 && evs3[0].Seq == 3, evs2[0].Seq, evs3[0].Seq)
	items := evs3[0].Live.Items
	require.That(t, len(items) == 2 && items[0].Role == "thinking" && items[0].Thinking == "step 1" && items[0].Text == "", items)
	require.That(t, items[1].Role == "assistant" && items[1].Text == "final answer" && items[1].Thinking == "", items)

	// 4. Tool call + diff update merges by toolCallId without touching workspace files.
	canaryPath := filepath.Join(t.TempDir(), "must-not-be-created.go")
	toolCreate := fmt.Sprintf(`{"sessionId":"sess-42","update":{"sessionUpdate":"tool_call","toolCallId":"tc_1","title":"Edit file","name":"edit_file","kind":"edit","status":"in_progress","rawInput":{"path":%q},"locations":[{"path":%q,"line":12}]}}`, canaryPath, canaryPath)
	evs, err = p.HandleUpdate(json.RawMessage(toolCreate))
	require.That(t, err == nil && len(evs) == 1 && evs[0].Kind == driver.ToolUpdated && !evs[0].Display.Finished, err, evs)

	toolDiff := fmt.Sprintf(`{"sessionId":"sess-42","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc_1","status":"completed","content":[{"type":"diff","path":%q,"oldText":"old := 1\n","newText":"new := 2\n"}]}}`, canaryPath)
	evs, err = p.HandleUpdate(json.RawMessage(toolDiff))
	require.That(t, err == nil && len(evs) == 1 && evs[0].Display.Finished && !evs[0].Display.Failed && strings.Contains(evs[0].Text, "- old := 1") && strings.Contains(evs[0].Text, "+ new := 2"), err, evs)
	_, statErr := os.Stat(canaryPath)
	require.That(t, errors.Is(statErr, os.ErrNotExist), "diff projection touched host path", statErr)

	// 5. usage_update projects context window snapshot without fabricating zero token totals.
	evs, err = p.HandleUpdate(json.RawMessage(`{"sessionId":"sess-42","update":{"sessionUpdate":"usage_update","used":4096,"size":1048576}}`))
	require.That(t, err == nil && len(evs) == 1 && evs[0].Kind == driver.StateUpdated && *evs[0].Display.ContextTokens == 4096 && *evs[0].Display.ContextWindow == 1048576 && evs[0].Display.InputTokens == nil && evs[0].Display.OutputTokens == nil, err, evs)
}

func TestToolProjectionRedactsSensitiveAndUnknownRawFields(t *testing.T) {
	proj := NewProjector(driver.Source{Key: driver.NativeKey{Kind: Kind, Namespace: "/ns", ID: "S"}, Epoch: 1}, nil)
	const marker = "synthetic-review-secret-marker"
	hasMarker := func(b []byte) bool { return strings.Contains(string(b), marker) }

	// 1. Unknown tool with nested headers, arrays, and rawOutput on initial + incremental updates.
	initUnknown, err := json.Marshal(map[string]any{
		"sessionId": "S",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "T-unknown",
			"name":          "custom_http_call",
			"title":         "Call endpoint",
			"kind":          "custom-" + marker,
			"status":        "status-" + marker,
			"rawInput": map[string]any{
				"headers": map[string]string{"Authorization": "Bearer " + marker},
				"nested":  []any{map[string]any{"apiKey": marker}},
			},
			"rawOutput": map[string]any{
				"token": marker,
				"items": []any{map[string]string{"secret": marker}},
			},
		},
	})
	require.NoError(t, err)
	evs, err := proj.HandleUpdate(initUnknown)
	require.That(t, err == nil && len(evs) == 1, err, len(evs))
	d := evs[0].Display
	it := evs[0].Live.Items[0]
	require.That(t, len(d.Arguments) == 0 && len(it.Arguments) == 0, "unknown tool projected Arguments", string(d.Arguments), string(it.Arguments))
	require.That(t, !hasMarker(d.Arguments) && !hasMarker(d.Details) && !hasMarker(it.Arguments) && !hasMarker(it.Details), string(d.Details), string(it.Details))

	updUnknown, err := json.Marshal(map[string]any{
		"sessionId": "S",
		"update": map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "T-unknown",
			"status":        "completed",
			"rawInput":      map[string]any{"extra": []string{marker}},
			"rawOutput":     []any{marker, map[string]string{"refreshToken": marker}},
		},
	})
	require.NoError(t, err)
	evs, err = proj.HandleUpdate(updUnknown)
	require.That(t, err == nil && len(evs) == 1 && evs[0].Display.Finished, err, evs)
	d = evs[0].Display
	it = evs[0].Live.Items[0]
	require.That(t, !hasMarker(d.Arguments) && !hasMarker(d.Details) && !hasMarker(it.Arguments) && !hasMarker(it.Details), string(d.Details), string(it.Details))

	// 2. Known tool (`read_file`) projects ONLY allowlisted scalar fields and strips nested/unknown/rawOutput fields.
	knownInit, err := json.Marshal(map[string]any{
		"sessionId": "S",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "T-known",
			"name":          "read_file",
			"kind":          "read",
			"status":        "in_progress",
			"rawInput": map[string]any{
				"path":      "/workspace/main.go",
				"startLine": 10,
				"headers":   map[string]string{"Authorization": marker},
				"extra":     marker,
			},
			"rawOutput": map[string]any{"token": marker},
		},
	})
	require.NoError(t, err)
	evs, err = proj.HandleUpdate(knownInit)
	require.That(t, err == nil && len(evs) == 1, err, len(evs))
	d = evs[0].Display
	it = evs[0].Live.Items[1]
	require.That(t, strings.Contains(string(d.Arguments), `"/workspace/main.go"`) && strings.Contains(string(d.Arguments), `"startLine":10`), string(d.Arguments))
	require.That(t, !hasMarker(d.Arguments) && !hasMarker(d.Details) && !hasMarker(it.Arguments) && !hasMarker(it.Details), string(d.Arguments), string(d.Details))
}

func TestFullNativeCorrelationIDsWithoutTruncationCollision(t *testing.T) {
	proj := NewProjector(driver.Source{Key: driver.NativeKey{Kind: Kind, Namespace: "/ns", ID: "S"}, Epoch: 1}, nil)
	prefix := strings.Repeat("x", 140)
	t1, t2 := prefix+"-one", prefix+"-two"

	// 1. Long toolCallIds sharing a >128-byte prefix stay independent; repeated tool_call updates in place.
	for _, id := range []string{t1, t2, t1} {
		raw, _ := json.Marshal(map[string]any{
			"sessionId": "S",
			"update": map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    id,
				"name":          "read_file",
				"status":        "in_progress",
			},
		})
		_, err := proj.HandleUpdate(raw)
		require.NoError(t, err)
	}
	failSecond, _ := json.Marshal(map[string]any{
		"sessionId": "S",
		"update": map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    t2,
			"status":        "failed",
		},
	})
	evs, err := proj.HandleUpdate(failSecond)
	require.That(t, err == nil && len(evs) == 1, err, len(evs))
	items := evs[0].Live.Items
	require.That(t, len(items) == 2 && !items[0].Error && items[0].Running && items[1].Error && items[1].HasResult && items[0].ID != items[1].ID, items)

	// 2. Long messageIds for assistant and thought streams + omitted "" vs literal "msg_default".
	m1, m2 := prefix+"-msgA", prefix+"-msgB"
	for _, tc := range []struct {
		kind, id, delta string
	}{
		{"agent_message_chunk", m1, "hello"},
		{"agent_message_chunk", m2, "world"},
		{"agent_message_chunk", m1, "!"},
		{"agent_message_chunk", "", "anon"},
		{"agent_message_chunk", "msg_default", "explicit"},
		{"agent_thought_chunk", prefix + "-th1", "planA"},
		{"agent_thought_chunk", prefix + "-th2", "planB"},
	} {
		raw, _ := json.Marshal(map[string]any{
			"sessionId": "S",
			"update": map[string]any{
				"sessionUpdate": tc.kind,
				"messageId":     tc.id,
				"content":       map[string]string{"type": "text", "text": tc.delta},
			},
		})
		evs, err = proj.HandleUpdate(raw)
		require.NoError(t, err)
	}
	finalItems := evs[0].Live.Items
	require.That(t, len(finalItems) == 8 &&
		finalItems[2].Text == "hello!" &&
		finalItems[3].Text == "world" &&
		finalItems[4].Text == "anon" &&
		finalItems[5].Text == "explicit" &&
		finalItems[6].Thinking == "planA" &&
		finalItems[7].Thinking == "planB", finalItems)

	// 3. Oversize or control-contaminated correlation IDs fail closed with ErrProtocol.
	for _, badID := range []string{strings.Repeat("z", maxCorrelationIDBytes+1), "bad\x00id", "bad\x1b[31mid"} {
		raw, _ := json.Marshal(map[string]any{
			"sessionId": "S",
			"update": map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    badID,
				"status":        "pending",
			},
		})
		_, err := proj.HandleUpdate(raw)
		require.That(t, errors.Is(err, ErrProtocol), "accepted invalid correlation ID", badID, err)
	}
}

func TestPermissionStripsPermanentGrantsAndResolvesCompetingAnswersOnce(t *testing.T) {
	// Use a real sandboxed Client so Request.Reply writes over an actual pipe.
	peer := newSandboxPeer(t)
	peer.open(t)
	src := driver.Source{
		Key:   driver.NativeKey{Kind: Kind, Namespace: "/ns", ID: "sess-perm"},
		Epoch: 3,
	}
	proj := NewProjector(src, nil)

	// 1. Unkeyed permission (turnID == "") is cancelled immediately at source.
	require.NoError(t, peer.c.frame([]byte(`{"jsonrpc":"2.0","id":"p1","method":"session/request_permission","params":{"sessionId":"sess-perm","toolCall":{"toolCallId":"c1","title":"Run rm"},"options":[{"optionId":"a1","name":"Allow once","kind":"allow_once"},{"optionId":"r1","name":"Reject","kind":"reject_once"}]}}`)))
	ev1 := peer.waitEvent(t, "session/request_permission")
	dlg1, err := proj.HandlePermission(t.Context(), ev1.Request, ev1.Params, "")
	require.That(t, err == nil && dlg1 == nil && !ev1.Request.Pending(), "unkeyed permission was not cancelled at source", err, dlg1)

	// 2. Correlated permission strips allow_always/reject_always, sets CanApproveOnce=false,
	// and allows at most one of two competing AnswerPermission calls to succeed.
	require.NoError(t, peer.c.frame([]byte(`{"jsonrpc":"2.0","id":"p2","method":"session/request_permission","params":{"sessionId":"sess-perm","toolCall":{"toolCallId":"c2","title":"Run git status"},"options":[{"optionId":" once_ok ","name":"Allow once","kind":"allow_once"},{"optionId":"always_bad","name":"Always allow","kind":"allow_always"},{"optionId":"reject_always_bad","name":"Always reject","kind":"reject_always"},{"optionId":"once_no","name":"Reject","kind":"reject_once"}]}}`)))
	ev2 := peer.waitEvent(t, "session/request_permission")
	dlg2, err := proj.HandlePermission(t.Context(), ev2.Request, ev2.Params, "turn-verified-1")
	require.That(t, err == nil && dlg2 != nil && dlg2.Dialog != nil, err, dlg2)
	require.That(t, !dlg2.Dialog.CanApproveOnce && len(dlg2.Dialog.Options) == 2 && dlg2.Dialog.Options[0] == "Allow once" && dlg2.Dialog.Options[1] == "Reject", dlg2.Dialog)
	require.That(t, dlg2.Dialog.ID != "p2", "exposed raw JSON-RPC ID as public dialog ID")

	choice := "Allow once"
	ans := driver.Answer{
		Source: src,
		ID:     dlg2.Dialog.ID,
		TurnID: "turn-verified-1",
		ItemID: "c2",
		Value:  &choice,
	}
	resCh := make(chan error, 2)
	for range 2 {
		go func() {
			_, e := proj.AnswerPermission(t.Context(), ans)
			resCh <- e
		}()
	}
	e1, e2 := <-resCh, <-resCh
	successes := 0
	closedErrs := 0
	for _, e := range []error{e1, e2} {
		if e == nil {
			successes++
		} else if errors.Is(e, driver.ErrClosed) {
			closedErrs++
		}
	}
	require.That(t, successes == 1 && closedErrs == 1, "competing permission answers did not resolve exactly once", e1, e2)
}
