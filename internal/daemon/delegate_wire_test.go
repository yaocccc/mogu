//go:build linux

package daemon_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func delegateTools(t *testing.T, cs *sdk.ClientSession) map[string]*sdk.Tool {
	t.Helper()
	list, err := cs.ListTools(t.Context(), nil)
	require.NoError(t, err)
	tools := make(map[string]*sdk.Tool)
	for _, tool := range list.Tools {
		tools[tool.Name] = tool
	}
	return tools
}

func TestDelegateToolGuidance(t *testing.T) {
	e := newDelegateControl(t, false)
	tools := delegateTools(t, e.client)
	archive := tools["archive_subagent"].Description
	for _, guidance := range []string{"reuse by default", "overall request is complete", "sure no follow-up is needed"} {
		require.That(t, strings.Contains(archive, guidance), archive)
	}
	for _, name := range []string{"send_message", "list_subagents", "interrupt_subagent", "archive_subagent"} {
		var schema struct {
			Properties map[string]struct{ Type, Description string }
		}
		require.NoError(t, json.Unmarshal([]byte(stringify(tools[name].InputSchema)), &schema))
		for key, field := range schema.Properties {
			if field.Description == "" || key == "operationId" && name != "list_subagents" && !strings.Contains(field.Description, "steer") {
				t.Errorf("missing guidance on %s.%s: %q", name, key, field.Description)
			}
		}
	}
	for _, tc := range []struct {
		tool, reason string
		args         map[string]string
	}{
		{"create_subagent", "invalid_arguments", map[string]string{"profile": "review", "title": "Check", "prompt": " "}},
		{"send_message", "invalid_arguments", map[string]string{"to": "child", "message": " "}},
		{"interrupt_subagent", "invalid_arguments", map[string]string{"logicalId": "child", "operationId": ""}},
		{"send_message", "subagent_not_found", map[string]string{"to": "absent", "message": "hello"}},
		{"archive_subagent", "subagent_not_found", map[string]string{"logicalId": "absent", "operationId": "op"}},
	} {
		got := stringify(e.tool(t, tc.tool, tc.args, true).Content)
		if !strings.Contains(got, tc.reason) {
			t.Errorf("%s: want %s, got %s", tc.tool, tc.reason, got)
		}
	}
}

type toolReceipt struct {
	proto.OperationStatus
	Action string
}

type toolList struct {
	Subagents []struct {
		LogicalID, Title, Model, Cwd, Status string
		Pending                              bool
		LastDispatch                         struct {
			proto.OperationStatus
			Summary          string
			SummaryTruncated bool
		}
	}
	Receipt toolReceipt
}

func (e delegateControl) checkReceipt(t *testing.T, want proto.OperationStatus, action string) {
	t.Helper()
	res := e.tool(t, "list_subagents", map[string]string{"operationId": want.OperationID}, false)
	var out toolList
	require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), &out))
	want.RouteID, want.NativeReceipt, want.Thinking = "", "", ""
	require.That(t, out.Subagents != nil && len(out.Subagents) == 0 && out.Receipt.Action == action && out.Receipt.OperationStatus == want, out, want)
}

func TestDelegateReceiptLookup(t *testing.T) {
	e := newDelegateControl(t, false)
	// Invalid selectors must not fall back to a full list.
	for _, args := range []map[string]any{
		{"operationId": nil}, {"logicalId": nil}, {"compact": nil}, {"includeArchived": nil},
		{"operationId": 1}, {"logicalId": false}, {"compact": "true"}, {"operation": "missing"},
	} {
		e.tool(t, "list_subagents", args, true)
	}
	for _, args := range []map[string]any{
		{"operationId": ""},
		{"operationId": " "},
		{"operationId": "initial", "includeArchived": false},
		{"operationId": "initial", "logicalId": "child"},
		{"operationId": "initial", "compact": false},
		{"logicalId": ""},
		{"logicalId": "  "},
	} {
		result := e.tool(t, "list_subagents", args, true)
		require.That(t, strings.Contains(stringify(result.Content), "invalid_arguments"), result.Content)
	}
	var missing string
	for _, id := range []string{"missing", "initial"} {
		result := e.tool(t, "list_subagents", map[string]string{"operationId": id}, true)
		msg := stringify(result.Content)
		require.That(t, strings.Contains(msg, "subagent_not_found") && (missing == "" || msg == missing), msg)
		require.That(t, strings.Contains(msg, "operationId") && strings.Contains(msg, "do not resend"), msg)
		missing = msg
	}
	require.That(t, commands(t, e.root, "prompt") == 1 && e.cxCount(t, "turn/start") == 0)
}

func TestDelegateListReroutedModel(t *testing.T) {
	e := newDelegateControl(t, false)
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"requests": []string{"command"}, "streamWhilePending": true, "holdTurn": true})
	op, child, dialog := e.start(t, "Reviewer")
	live := e.w.until(child, 5*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && s.Meta.Model.ID == "codex-fixture-mini"
	})
	before := e.cxCount(t, "thread/read")
	var list toolList
	res := e.tool(t, "list_subagents", map[string]string{}, false)
	require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), &list))
	require.That(t, len(list.Subagents) == 1 && list.Subagents[0].LogicalID == op.LogicalID && list.Subagents[0].Model == live.Meta.Model.ID, list)
	res = e.tool(t, "list_subagents", map[string]any{"logicalId": op.LogicalID, "compact": true}, false)
	var compact toolList
	require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), &compact))
	require.That(t, len(compact.Subagents) == 1, compact)
	row := compact.Subagents[0]
	require.That(t, row.LogicalID == op.LogicalID && row.Title == "Reviewer" && row.Model == "" && row.Pending && row.LastDispatch.OperationID == op.OperationID, row)
	res = e.tool(t, "list_subagents", map[string]string{"logicalId": "missing"}, false)
	require.That(t, stringify(res.StructuredContent) == `{"subagents":[]}`, res.StructuredContent)
	require.That(t, e.cxCount(t, "thread/read") == before, "listing reread native history for a live model")

	edgeAnswer(e.w, child, dialog)
	e.w.until(child, 5*time.Second, func(s proto.Snapshot) bool {
		return s.Meta.Busy && len(s.Meta.Dialogs) == 0 && s.Meta.Model.ID == live.Meta.Model.ID
	})
	res = e.tool(t, "send_message", map[string]string{"to": op.LogicalID, "message": "additional context"}, false)
	var steer toolReceipt
	require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), &steer))
	require.That(t, steer.Action == "steer", steer)
	e.checkReceipt(t, steer.OperationStatus, "steer")
	e.checkReceipt(t, op, "dispatch")
	starts, steers := e.cxCount(t, "turn/start"), e.cxCount(t, "turn/steer")
	require.That(t, steer.State == "accepted" && starts == 1 && steers == 1, steer, starts, steers)
	require.That(t, op.NativeReceipt != "" && steer.NativeReceipt == op.NativeReceipt, op, steer)
}

func awaitQuietReplies(t *testing.T, w *wire, session string, replies int) {
	t.Helper()
	w.until(session, 5*time.Second, func(s proto.Snapshot) bool {
		require.That(t, slices.Equal(journeyUsers(s), []string{"/fixture-hold"}), journeyUsers(s))
		n := 0
		for _, v := range s.Items {
			if v.Role == "assistant" && v.Text == "Fixture prompt completed" {
				n++
			}
		}
		return !s.Meta.Busy && n == replies
	})
}

func TestPiMCPDelegateCodex(t *testing.T) {
	const description = "Check changes independently"
	trace := filepath.Join(t.TempDir(), "agy.jsonl")
	t.Setenv("FAKE_AGY_TRACE_FILE", trace)
	e := edgeBackendFixture(t, func(cfg *daemon.Config) {
		cfg.BackendConfigs = append(cfg.BackendConfigs, daemon.BackendConfig{
			ID: "agy", Driver: "agy", Enabled: true, Bin: fakeAgyScript(t), Root: filepath.Join(t.TempDir(), ".gemini", "antigravity-cli"),
		})
		cfg.Delegates = map[string]daemon.DelegateProfile{
			"review": {Backend: "cx", Model: "codex-fixture", Description: description},
			"stream": {Backend: "agy", Model: "gemini-4-neon", Description: "Stream a reply"},
		}
	})
	// Hold each child turn on a native approval. The MCP call must return a
	// receipt before we can approve it and let the fake writer finish.
	writeJSON(t, filepath.Join(e.cxHome, "fixture.json"), map[string]any{"mcp": "capture", "requests": []string{"command"}})
	parent := e.newEdgeSession(e.pi, "parent")
	e.submit(parent.Session, e.pi, "initial", "/fixture-hold", "accepted")
	pid, _ := e.piCalls(t)
	cs := piMCP(t, e.fixture, pid).connect(t)
	tools := delegateTools(t, cs)
	for _, name := range []string{"ask_question", "create_subagent", "list_subagents", "send_message", "interrupt_subagent", "archive_subagent"} {
		require.That(t, tools[name] != nil, "missing parent tool", name)
	}
	create := tools["create_subagent"]
	require.That(t, strings.Contains(create.Description, "parallel") && strings.Contains(create.Description, "independent review"), create.Description)
	require.That(t, strings.Contains(tools["send_message"].Description, "write scope"), tools["send_message"].Description)
	var schema struct {
		Required   []string
		Properties map[string]struct {
			Enum        []string
			Type        string
			Description string
		}
	}
	require.NoError(t, json.Unmarshal([]byte(stringify(create.InputSchema)), &schema))
	require.That(t, slices.Equal(schema.Properties["profile"].Enum, []string{"review", "stream"}) && strings.Contains(stringify(create), description), create)

	require.That(t, schema.Properties["worktree"].Type == "boolean" && !slices.Contains(schema.Required, "worktree"), create.InputSchema)
	title := schema.Properties["title"].Description
	require.That(t, slices.Contains(schema.Required, "title") && strings.Contains(create.Description, "title"), create)
	for _, term := range []string{"short", "distinct", "task-specific", "session name", "Mogu"} {
		require.That(t, strings.Contains(title, term), title, term)
	}

	call := func(name string, args map[string]string, out any) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		require.NoError(t, err)
		require.That(t, !res.IsError, name, res.Content)
		require.NoError(t, json.Unmarshal([]byte(stringify(res.StructuredContent)), out))
	}
	var first toolReceipt
	call("create_subagent", map[string]string{"profile": "review", "title": "Reviewer", "prompt": "check one"}, &first)
	require.That(t, first.Action == "dispatch", first)
	require.That(t, first.LogicalID != "" && first.LogicalID != parent.LogicalID && first.OperationID != "" && first.State == "accepted", first)
	child := callResult[proto.SessionOpened](e.w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: first.LogicalID}).Session
	require.That(t, child.Session != parent.Session && child.DelegatedBy == parent.LogicalID && child.ParentLogicalID == "" && child.Cwd == e.root && child.Source == "cx" && child.BackendID == "", child)
	grant, _ := codexMCP(t, e, "start", "send_message")
	childTools := delegateTools(t, grant.connect(t))
	require.That(t, len(childTools) == 2 && childTools["ask_question"] != nil && childTools["send_message"] != nil, "unexpected child tools", childTools)
	report := childTools["send_message"].Description
	require.That(t, strings.Contains(report, "your parent") && !strings.Contains(report, "write scope") && !strings.Contains(report, "create_subagent"), report)

	finish := func(op proto.OperationStatus) {
		t.Helper()
		d := e.w.singleRouteDialog(child.Session, 3*time.Second)
		got := e.op(op.OperationID)
		require.That(t, got.LogicalID == child.LogicalID && got.RouteID == e.cx && got.State == "accepted", got)
		edgeAnswer(e.w, child.Session, d)
		e.await(t, op.OperationID, "completed")
	}
	// First completion must start a fresh parent turn, without a list call.
	e.settle(t)
	e.await(t, "initial", "completed")
	finish(first.OperationStatus)
	awaitQuietReplies(t, e.w, parent.Session, 1)
	// Reuse the same child, this time keeping the parent busy for a steer.
	e.submit(parent.Session, e.pi, "followup", "/fixture-hold", "accepted")
	var second toolReceipt
	call("send_message", map[string]string{"to": child.LogicalID, "message": "check two"}, &second)
	require.That(t, second.Action == "dispatch", second)
	require.That(t, second.LogicalID == child.LogicalID && second.OperationID != "" && second.OperationID != first.OperationID && second.State == "accepted", second)
	finish(second.OperationStatus)
	delegateControl{e, parent.Session, cs}.checkReceipt(t, e.op(first.OperationID), "dispatch")
	waitFor(t, 5*time.Second, "second parent notification", func() bool { return commands(t, e.root, "prompt") >= 4 })
	_, inputs := e.piCalls(t)
	require.That(t, len(inputs) == 4 && strings.Contains(inputs[1], "fixture answer") && strings.Contains(inputs[3], "fixture answer"), inputs)
	e.requirePiDelivery(t, []string{"/fixture-hold", inputs[1], "/fixture-hold", inputs[3]}, 3)
	require.That(t, e.cxCount(t, "create") == 1 && e.cxCount(t, "turn/start") == 2, "unexpected child native writes")
	users := journeyUsers(e.w.snapshot(child.Session))
	require.That(t, slices.Equal(users, []string{"check one", "check two"}), users)

	var list toolList
	call("list_subagents", map[string]string{}, &list)
	require.That(t, len(list.Subagents) == 1, list)
	row := list.Subagents[0]
	require.That(t, row.LogicalID == child.LogicalID && row.Title == "Reviewer" && row.Model == "codex-fixture" && row.Cwd == e.root && row.Status != "", row)
	last := row.LastDispatch
	require.That(t, last.OperationID == second.OperationID && last.State == "completed" && strings.Contains(last.Summary, "fixture answer"), last)

	// AGY sends cumulative frames with separate thinking, not a finished display message.
	var agy proto.OperationStatus
	call("create_subagent", map[string]string{"profile": "stream", "title": "Worker", "prompt": "stream"}, &agy)
	e.await(t, agy.OperationID, "completed")
	waitFor(t, 5*time.Second, "AGY parent notification", func() bool { return commands(t, e.root, "prompt") >= 5 })
	_, inputs = e.piCalls(t)
	require.That(t, len(inputs) == 5, inputs)
	list.Subagents = nil
	call("list_subagents", map[string]string{}, &list)
	want := fmt.Sprintf("[Subagent %s · operation %s · completed]\nhello world!", agy.LogicalID, agy.OperationID)
	for _, row := range list.Subagents {
		if row.LogicalID == agy.LogicalID {
			last := row.LastDispatch
			require.That(t, last.OperationID == agy.OperationID && last.State == "completed", last)
			if inputs[4] != want || last.Summary != "hello world!" {
				t.Fatalf("AGY report=%q summary=%q", inputs[4], last.Summary)
			}
			checkAgyRejection(t, delegateControl{e, parent.Session, cs}, agy.LogicalID, trace, inputs)
			return
		}
	}
	t.Fatal("AGY child missing from list", list)
}

func checkAgyRejection(t *testing.T, e delegateControl, child, trace string, inputs []string) {
	t.Helper()
	gate := filepath.Join(e.root, "reject")
	op := e.dispatch(t, "send_message", map[string]string{"to": child, "message": "reject-pre:" + gate})
	require.That(t, op.State == "send_attempting" && op.LogicalID == child, op)
	res := e.tool(t, "send_message", map[string]string{"to": child, "message": "reject-pre"}, true)
	require.That(t, strings.Contains(stringify(res.Content), "writer_busy"), res.Content)

	// Retry only the ledger CAS. The failure must already be durable at wake.
	daemon.InstallReviewFault(e.s, op.OperationID, "failed")
	writeJSON(t, gate, true)
	waitFor(t, 5*time.Second, "late rejection report", func() bool { return commands(t, e.root, "prompt") > len(inputs) })
	failed := e.op(op.OperationID)
	require.That(t, failed.State == "failed" && failed.NotDelivered && failed.Reason == "not_accepted", failed)
	prompts := 0
	for _, row := range edgeRows(t, trace) {
		if row["event"] == "session/prompt" {
			prompts++
		}
	}
	require.That(t, prompts == 2, "expected only stream and idle reuse", prompts)
	want := fmt.Sprintf("[Subagent %s · operation %s · failed]\nnot_accepted", child, op.OperationID)
	_, got := e.piCalls(t)
	require.That(t, slices.Equal(got, append(inputs, want)), got)
}
